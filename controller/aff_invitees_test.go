package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Replace only the PostgreSQL function at the row boundary; SQLite still runs Scan.
func requestAffInvitees(t *testing.T, dialect common.DatabaseType, query string, result any) (*httptest.ResponseRecorder, []any) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	previousDB, previousType := model.DB, common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(dialect)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		assert.NoError(t, sqlDB.Close())
	})

	var args []any
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:aff_invitees", func(tx *gorm.DB) {
		require.Equal(t, "select pero_affiliate.invitees(?, ?, ?)::text", tx.Statement.SQL.String())
		args = tx.Statement.Vars
		if err, ok := result.(error); ok {
			tx.AddError(err)
			return
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("select ?")
		tx.Statement.Vars = []any{result}
	}))

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/user/aff/invitees"+query, nil)
	c.Set("id", 68)
	GetAffInvitees(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	return recorder, args
}

func TestAffInviteesUsesAuthenticatedOwnerAndPreservesJSON(t *testing.T) {
	const data = `{"total":1,"offset":0,"limit":20,"share_rate":0.10,"month_start":1764518400,"month_commission_quota":12345,"total_commission_quota":9007199254740993,"items":[{"email":"3***@q***.com","created_at":1765950851,"month_commission_quota":500000,"total_commission_quota":500000}]}`
	recorder, args := requestAffInvitees(t, common.DatabaseTypePostgreSQL, "?user_id=999&owner=999", data)
	assert.Equal(t, []any{68, 0, 20}, args)
	var body struct {
		Success bool              `json:"success"`
		Message string            `json:"message"`
		Data    common.RawMessage `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
	assert.True(t, body.Success)
	assert.Empty(t, body.Message)
	assert.Equal(t, data, string(body.Data))
}

func TestAffInviteesPagination(t *testing.T) {
	for _, tc := range []struct {
		query         string
		offset, limit int
	}{
		{"?p=3&page_size=50", 100, 50},
		{"?page_size=1000", 0, 100},
		{"?p=0", 0, 20},
		{"?p=abc", 0, 20},
		{"?p=-1&page_size=-5", 0, 20},
		{"?p=2&page_size=0", 20, 20},
		{"?p=2147483647&page_size=100", 9999900, 100},
	} {
		t.Run(tc.query, func(t *testing.T) {
			recorder, args := requestAffInvitees(t, common.DatabaseTypePostgreSQL, tc.query, `{}`)
			assert.Equal(t, []any{68, tc.offset, tc.limit}, args)
			assert.JSONEq(t, `{"success":true,"message":"","data":{}}`, recorder.Body.String())
		})
	}
}

func TestAffInviteesRejectsQueryFailureAndInvalidResults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result any
	}{
		{"query error", errors.New("database unavailable")},
		{"empty", ""},
		{"malformed", `{"total":`},
		{"null", `null`},
		{"array", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, _ := requestAffInvitees(t, common.DatabaseTypePostgreSQL, "", tc.result)
			assert.JSONEq(t, `{"success":false,"message":"Failed to load invited users","message_key":"Failed to load invited users"}`, recorder.Body.String())
		})
	}
}

func TestAffInviteesNonPostgreSQLReturnsEmptyPage(t *testing.T) {
	for _, dialect := range []common.DatabaseType{common.DatabaseTypeSQLite, common.DatabaseTypeMySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			recorder, args := requestAffInvitees(t, dialect, "?p=3&page_size=50", nil)
			assert.Nil(t, args)
			assert.JSONEq(t, `{"success":true,"message":"","data":{"total":0,"offset":100,"limit":50,"share_rate":null,"month_start":0,"month_commission_quota":null,"total_commission_quota":null,"items":[]}}`, recorder.Body.String())
		})
	}
}
