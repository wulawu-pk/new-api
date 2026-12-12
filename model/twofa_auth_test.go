package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestValidateTOTPCodeWithStepMatchesDefaultWindow(t *testing.T) {
	secret := "JBSWY3DPEHPK3PXP"
	now := time.Unix(1700000010, 0).UTC()
	for _, offset := range []int64{-2, -1, 0, 1, 2} {
		code, err := totp.GenerateCode(secret, now.Add(time.Duration(offset)*30*time.Second))
		require.NoError(t, err)
		want, err := totp.ValidateCustom(code, secret, now, totp.ValidateOpts{
			Period: 30, Skew: 1, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
		})
		require.NoError(t, err)
		valid, step := common.ValidateTOTPCodeWithStep(secret, code, now)
		assert.Equal(t, want, valid, "offset %d", offset)
		if want {
			assert.Equal(t, now.Unix()/30+offset, step)
			valid, spacedStep := common.ValidateTOTPCodeWithStep(secret, code[:3]+" "+code[3:], now)
			assert.True(t, valid)
			assert.Equal(t, step, spacedStep)
		} else {
			assert.Zero(t, step)
		}
	}
	for _, code := range []string{"12345", "abcdef", "1234567"} {
		valid, step := common.ValidateTOTPCodeWithStep(secret, code, now)
		assert.False(t, valid)
		assert.Zero(t, step)
	}
}

func TestValidateTOTPAndUpdateUsageRejectsReplayAndAcceptsNextStep(t *testing.T) {
	truncateTables(t)
	db := DB
	secret := "JBSWY3DPEHPK3PXP"
	twoFA := TwoFA{UserId: 101, Secret: secret, IsEnabled: true, FailedAttempts: 2}
	require.NoError(t, db.Create(&twoFA).Error)
	assert.Zero(t, twoFA.LastUsedStep)
	stale := loadTwoFA(t, db, twoFA.Id)

	now := time.Now().UTC()
	step := now.Unix() / 30
	code, err := totp.GenerateCode(secret, now)
	require.NoError(t, err)
	accepted, err := twoFA.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	require.True(t, accepted)
	stored := loadTwoFA(t, db, twoFA.Id)
	assert.Equal(t, step, stored.LastUsedStep)
	assert.Zero(t, stored.FailedAttempts)
	require.NotNil(t, stored.LastUsedAt)

	// 拒绝重放不能覆盖另一个请求累积的失败计数及最后使用时间。
	require.NoError(t, db.Model(&TwoFA{}).Where("id = ?", twoFA.Id).Update("failed_attempts", 2).Error)
	for _, candidate := range []*TwoFA{&twoFA, stale, loadTwoFA(t, db, twoFA.Id)} {
		replayed, err := candidate.ValidateTOTPAndUpdateUsage(code)
		require.NoError(t, err)
		assert.False(t, replayed)
	}
	replayedState := loadTwoFA(t, db, twoFA.Id)
	assert.Equal(t, 2, replayedState.FailedAttempts)
	assert.Equal(t, stored.LastUsedStep, replayedState.LastUsedStep)
	require.NotNil(t, replayedState.LastUsedAt)
	assert.True(t, stored.LastUsedAt.Equal(*replayedState.LastUsedAt))

	nextCode, err := totp.GenerateCode(secret, time.Unix((step+1)*30, 0).UTC())
	require.NoError(t, err)
	next, err := stale.ValidateTOTPAndUpdateUsage(nextCode)
	require.NoError(t, err)
	require.True(t, next)
	assert.Equal(t, step+1, loadTwoFA(t, db, twoFA.Id).LastUsedStep)
	older, err := stale.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	assert.False(t, older)

	invalid, err := stale.ValidateTOTPAndUpdateUsage("invalid")
	require.NoError(t, err)
	assert.False(t, invalid)
	assert.Equal(t, 1, loadTwoFA(t, db, twoFA.Id).FailedAttempts)
}

func TestValidateTOTPAndUpdateUsageAllowsOnlyOneConcurrentClaim(t *testing.T) {
	db := newTwoFATestDB(t)
	secret := "JBSWY3DPEHPK3PXP"
	twoFA := TwoFA{UserId: 102, Secret: secret, IsEnabled: true}
	require.NoError(t, db.Create(&twoFA).Error)
	code, err := totp.GenerateCode(secret, time.Now().UTC())
	require.NoError(t, err)

	candidates := []*TwoFA{loadTwoFA(t, db, twoFA.Id), loadTwoFA(t, db, twoFA.Id)}
	type result struct {
		accepted bool
		err      error
	}
	results := make(chan result, len(candidates))
	start := make(chan struct{})
	for _, candidate := range candidates {
		go func() {
			<-start
			accepted, err := candidate.ValidateTOTPAndUpdateUsage(code)
			results <- result{accepted: accepted, err: err}
		}()
	}
	close(start)

	accepted := 0
	for range candidates {
		result := <-results
		require.NoError(t, result.err)
		if result.accepted {
			accepted++
		}
	}
	require.Equal(t, 1, accepted)
	stored := loadTwoFA(t, db, twoFA.Id)
	assert.Positive(t, stored.LastUsedStep)
	assert.Zero(t, stored.FailedAttempts)
}

func TestTwoFAMigrationInitializesLastUsedStepForExistingRows(t *testing.T) {
	db := newTwoFATestDB(t)
	require.NoError(t, db.Migrator().DropColumn(&TwoFA{}, "LastUsedStep"))
	require.NoError(t, db.Model(&TwoFA{}).Create(map[string]any{
		"user_id": 103, "secret": "JBSWY3DPEHPK3PXP", "is_enabled": true, "failed_attempts": 2,
	}).Error)
	for range 2 {
		require.NoError(t, db.AutoMigrate(&TwoFA{}))
	}

	var migrated TwoFA
	require.NoError(t, db.First(&migrated, 1).Error)
	assert.Zero(t, migrated.LastUsedStep)
	assert.Equal(t, 2, migrated.FailedAttempts)
	assert.True(t, migrated.IsEnabled)
	assert.Equal(t, "JBSWY3DPEHPK3PXP", migrated.Secret)
	assert.True(t, db.Migrator().HasIndex(&TwoFA{}, "UserId"))
	assert.True(t, db.Migrator().HasIndex(&TwoFA{}, "DeletedAt"))
	duplicate := migrated
	duplicate.Id = 0
	assert.Error(t, db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).Create(&duplicate).Error)
	code, err := totp.GenerateCode(migrated.Secret, time.Now().UTC())
	require.NoError(t, err)
	accepted, err := migrated.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	assert.True(t, accepted)
	assert.Positive(t, loadTwoFA(t, db, migrated.Id).LastUsedStep)
}

func newTwoFATestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	var version string
	require.NoError(t, db.Raw("SELECT sqlite_version()").Scan(&version).Error)
	t.Logf("SQLite version: %s", version)
	require.NoError(t, db.AutoMigrate(&TwoFA{}))
	previousDB := DB
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		require.NoError(t, sqlDB.Close())
	})
	return db
}

func loadTwoFA(t *testing.T, db *gorm.DB, id int) *TwoFA {
	t.Helper()
	var twoFA TwoFA
	require.NoError(t, db.First(&twoFA, id).Error)
	return &twoFA
}
