package service

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func configureDisposableEmailPolicy(t *testing.T) {
	t.Helper()
	previousChecker := disposableEmailChecker
	previousDomain, previousAlias := common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled
	previousWhitelist := common.EmailDomainWhitelist
	common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled = false, false
	t.Cleanup(func() {
		disposableEmailChecker = previousChecker
		common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled = previousDomain, previousAlias
		common.EmailDomainWhitelist = previousWhitelist
	})
}

func TestValidateAccountEmailDisposable(t *testing.T) {
	for _, test := range []struct {
		name       string
		disposable bool
		checkError error
		wantError  error
	}{
		{name: "disposable", disposable: true, wantError: ErrAccountEmailDisposable},
		{name: "regular"},
		{name: "unavailable", checkError: errors.New("unavailable")},
		{name: "error overrides result", disposable: true, checkError: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			configureDisposableEmailPolicy(t)
			calls := 0
			disposableEmailChecker = func(email string) (bool, error) {
				calls++
				assert.Equal(t, "person@inbox.mailinator.com", email)
				return test.disposable, test.checkError
			}
			email, err := ValidateAccountEmail(" Person@Inbox.Mailinator.com ")
			assert.ErrorIs(t, err, test.wantError)
			assert.Equal(t, 1, calls)
			if test.wantError != nil {
				assert.Empty(t, email)
				assert.EqualError(t, err, "Temporary email addresses are not supported. Please use a regular email address.")
			} else {
				assert.Equal(t, "person@inbox.mailinator.com", email)
			}
		})
	}
}

func TestValidateAccountEmailDisposablePreservesPolicyOrder(t *testing.T) {
	for _, test := range []struct {
		name, email string
		domain      bool
		alias       bool
		want        error
	}{
		{"format before policies", "invalid+alias", true, true, ErrAccountEmailInvalid},
		{"address length", strings.Repeat("a", 40) + "@example.com", false, false, ErrAccountEmailInvalid},
		{"whitelist before disposable", "user@mailinator.com", true, false, ErrAccountEmailRestricted},
		{"plus alias before disposable", "user+tag@example.com", false, true, ErrAccountEmailRestricted},
		{"dot alias before disposable", "first.last@example.com", true, true, ErrAccountEmailRestricted},
		{"whitelisted domain still checked", "user@example.com", true, true, ErrAccountEmailDisposable},
		{"aliases allowed when disabled", "first.last+tag@example.com", false, false, ErrAccountEmailDisposable},
	} {
		t.Run(test.name, func(t *testing.T) {
			configureDisposableEmailPolicy(t)
			common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled = test.domain, test.alias
			common.EmailDomainWhitelist = []string{"example.com"}
			calls := 0
			disposableEmailChecker = func(string) (bool, error) { calls++; return true, nil }
			_, err := ValidateAccountEmail(test.email)
			assert.ErrorIs(t, err, test.want)
			if errors.Is(test.want, ErrAccountEmailDisposable) {
				assert.Equal(t, 1, calls)
			} else {
				assert.Zero(t, calls)
			}
		})
	}
}

func setupDisposableEmailDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	previousDB, previousType := model.DB, common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		assert.NoError(t, connection.Close())
	})
	return db
}

func TestCheckDisposableEmailSkipsNonPostgres(t *testing.T) {
	previousDB, previousType := model.DB, common.MainDatabaseType()
	model.DB = nil // Any database access would panic.
	t.Cleanup(func() { model.DB = previousDB; common.SetMainDatabaseType(previousType) })
	for _, databaseType := range []common.DatabaseType{common.DatabaseTypeSQLite, common.DatabaseTypeMySQL} {
		t.Run(string(databaseType), func(t *testing.T) {
			common.SetMainDatabaseType(databaseType)
			disposable, err := checkDisposableEmail("person@mailinator.com")
			assert.NoError(t, err)
			assert.False(t, disposable)
		})
	}
}

func TestCheckDisposableEmailPostgresQuery(t *testing.T) {
	for _, result := range []bool{true, false} {
		t.Run(strconv.FormatBool(result), func(t *testing.T) {
			db := setupDisposableEmailDatabase(t)
			calls := 0
			require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:disposable", func(tx *gorm.DB) {
				calls++
				assert.Equal(t, "select pero_gift_guard.is_disposable(?)", tx.Statement.SQL.String())
				assert.Equal(t, []any{"person@inbox.mailinator.com"}, tx.Statement.Vars)
				deadline, ok := tx.Statement.Context.Deadline()
				require.True(t, ok)
				assert.Positive(t, time.Until(deadline))
				assert.LessOrEqual(t, time.Until(deadline), 2*time.Second)
				tx.Statement.SQL.Reset()
				tx.Statement.SQL.WriteString("select ?")
				tx.Statement.Vars = []any{result}
			}))
			disposable, err := checkDisposableEmail("person@inbox.mailinator.com")
			assert.NoError(t, err)
			assert.Equal(t, result, disposable)
			assert.Equal(t, 1, calls)
		})
	}
}

func TestValidateAccountEmailDisposableDatabaseFailuresAllowAndLogDomain(t *testing.T) {
	for _, scenario := range []string{"missing schema", "permission denied", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			configureDisposableEmailPolicy(t)
			db := setupDisposableEmailDatabase(t)
			disposableEmailChecker = checkDisposableEmail
			var logs bytes.Buffer
			previousWriter := gin.DefaultWriter
			gin.DefaultWriter = &logs
			t.Cleanup(func() { gin.DefaultWriter = previousWriter })
			db.Logger = logger.New(log.New(&logs, "", 0), logger.Config{LogLevel: logger.Info})
			if scenario != "missing schema" {
				require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:failure", func(tx *gorm.DB) {
					if scenario == "timeout" {
						_, ok := tx.Statement.Context.Deadline()
						require.True(t, ok, "query must have a timeout")
						<-tx.Statement.Context.Done()
						tx.AddError(tx.Statement.Context.Err())
						return
					}
					tx.AddError(errors.New("permission denied for private-person@mailinator.com"))
				}))
			}
			email, err := ValidateAccountEmail("private-person@mailinator.com")
			assert.NoError(t, err)
			assert.Equal(t, "private-person@mailinator.com", email)
			assert.Contains(t, logs.String(), "mailinator.com")
			assert.NotContains(t, logs.String(), "private-person")
		})
	}
}
