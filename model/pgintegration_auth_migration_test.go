//go:build pgintegration

package model

import (
	"sync"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 每个请求持有独立的旧对象快照，模拟不同节点同时验证同一码。
func pgClaimTOTP(t *testing.T, candidate TwoFA, code string) {
	t.Helper()
	const workers = 32
	type result struct {
		accepted bool
		err      error
	}
	results := make([]result, workers)
	start := make(chan struct{})
	var ready, group sync.WaitGroup
	ready.Add(workers)
	for i := range workers {
		group.Go(func() {
			copy := candidate
			ready.Done()
			<-start
			results[i].accepted, results[i].err = copy.ValidateTOTPAndUpdateUsage(code)
		})
	}
	ready.Wait()
	close(start)
	group.Wait()
	accepted := 0
	for _, result := range results {
		require.NoError(t, result.err)
		if result.accepted {
			accepted++
		}
	}
	assert.Equal(t, 1, accepted, "同一时间步只允许一个请求成功")
}

func TestPGTOTPConcurrentLegacyAndNextStep(t *testing.T) {
	db := setupPGIntegration(t, &TwoFA{})
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "pgintegration", AccountName: "fixture"})
	require.NoError(t, err)
	// 省略 last_used_step，验证数据库默认值对历史记录的兼容性。
	require.NoError(t, db.Model(&TwoFA{}).Create(map[string]any{
		"user_id": 101, "secret": key.Secret(), "is_enabled": true, "failed_attempts": 2,
	}).Error)
	var stale TwoFA
	require.NoError(t, db.Where("user_id = ?", 101).First(&stale).Error)
	require.Zero(t, stale.LastUsedStep)
	now := time.Now().UTC()
	if now.Unix()%30 >= 10 {
		time.Sleep(time.Until(time.Unix((now.Unix()/30+1)*30, 0)) + 100*time.Millisecond)
		now = time.Now().UTC()
	}
	step := now.Unix() / 30
	code, err := totp.GenerateCode(key.Secret(), now)
	require.NoError(t, err)
	nextCode, err := totp.GenerateCode(key.Secret(), time.Unix((step+1)*30, 0))
	require.NoError(t, err)
	// 极少数相邻步会碰巧生成相同数字，换一份测试种子以保持断言确定。
	for code == nextCode {
		key, err = totp.Generate(totp.GenerateOpts{Issuer: "pgintegration", AccountName: "fixture"})
		require.NoError(t, err)
		stale.Secret = key.Secret()
		require.NoError(t, db.Model(&TwoFA{}).Where("id = ?", stale.Id).Update("secret", stale.Secret).Error)
		code, err = totp.GenerateCode(stale.Secret, now)
		require.NoError(t, err)
		nextCode, err = totp.GenerateCode(stale.Secret, time.Unix((step+1)*30, 0))
		require.NoError(t, err)
	}
	pgClaimTOTP(t, stale, code)
	var stored TwoFA
	require.NoError(t, db.First(&stored, stale.Id).Error)
	assert.Equal(t, step, stored.LastUsedStep)
	assert.Zero(t, stored.FailedAttempts)
	require.NotNil(t, stored.LastUsedAt)
	accepted, err := stale.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	assert.False(t, accepted)

	// 等待真实时钟进入下一时间步，避免驱动计时器跨越虚拟时钟边界。
	time.Sleep(time.Until(time.Unix((step+1)*30, 0)) + 100*time.Millisecond)
	pgClaimTOTP(t, stale, nextCode)
	require.NoError(t, db.First(&stored, stale.Id).Error)
	assert.Equal(t, step+1, stored.LastUsedStep)
	accepted, err = stale.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	assert.False(t, accepted)
}

func TestPGMigrationRC4746(t *testing.T) {
	previousRetireAt := legacyAccessTokenRetireAt.Load()
	t.Cleanup(func() { legacyAccessTokenRetireAt.Store(previousRetireAt) })
	for _, upgrade := range []bool{false, true} {
		name := "fresh"
		if upgrade {
			name = "upgrade_rc47_46"
		}
		t.Run(name, func(t *testing.T) {
			db := setupPGIntegration(t)
			var oldTask, oldTwoFA string
			if upgrade {
				// 保留旧表的所有类型、约束与索引，仅移除 rc47.47 新增结构。
				require.NoError(t, db.AutoMigrate(&Task{}, &TwoFA{}))
				require.NoError(t, db.Migrator().DropColumn(&Task{}, "SettlePending"))
				require.NoError(t, db.Migrator().DropColumn(&Task{}, "SettleTargetQuota"))
				require.NoError(t, db.Migrator().DropColumn(&TwoFA{}, "LastUsedStep"))
				assert.False(t, db.Migrator().HasTable(&BillingCompensation{}))
				assert.False(t, db.Migrator().HasTable(&BillingLedger{}))
				task := Task{TaskID: "legacy-task", UserId: 123, ChannelId: 7, Quota: 100,
					Status: TaskStatusFailure, RefundPending: true, Group: "legacy",
					Properties:  Properties{OriginModelName: "legacy-model"},
					PrivateData: TaskPrivateData{BillingSource: "wallet", TokenId: 88}}
				task.SetData(map[string]any{"legacy": true})
				require.NoError(t, db.Omit("SettlePending", "SettleTargetQuota").Create(&task).Error)
				key, err := totp.Generate(totp.GenerateOpts{Issuer: "pgintegration", AccountName: "legacy"})
				require.NoError(t, err)
				twoFA := TwoFA{UserId: 123, Secret: key.Secret(), IsEnabled: true, FailedAttempts: 2}
				require.NoError(t, db.Omit("LastUsedStep").Create(&twoFA).Error)
				require.NoError(t, db.Raw("SELECT to_jsonb(t)::text FROM tasks t WHERE id = ?", task.ID).Scan(&oldTask).Error)
				require.NoError(t, db.Raw("SELECT to_jsonb(t)::text FROM two_fas t WHERE id = ?", twoFA.Id).Scan(&oldTwoFA).Error)
			}
			// 调用应用启动时的完整迁移入口，并重复执行验证幂等性。
			for range 2 {
				require.NoError(t, migrateDB())
			}
			assert.True(t, db.Migrator().HasColumn(&Task{}, "SettlePending"))
			assert.True(t, db.Migrator().HasColumn(&Task{}, "SettleTargetQuota"))
			assert.True(t, db.Migrator().HasColumn(&TwoFA{}, "LastUsedStep"))
			for _, index := range []struct {
				model any
				field string
			}{
				{&Task{}, "SettlePending"}, {&Task{}, "RefundPending"}, {&Task{}, "TaskID"},
				{&TwoFA{}, "UserId"}, {&TwoFA{}, "DeletedAt"},
				{&BillingCompensation{}, "UserId"}, {&BillingCompensation{}, "Status"},
				{&BillingCompensation{}, "IdemKey"}, {&BillingLedger{}, "IdemKey"}, {&BillingLedger{}, "CreatedAt"},
			} {
				assert.True(t, db.Migrator().HasIndex(index.model, index.field), "索引 %s", index.field)
			}
			if upgrade {
				var unchanged bool
				require.NoError(t, db.Raw("SELECT (to_jsonb(t) - 'settle_pending' - 'settle_target_quota') = ?::jsonb FROM tasks t", oldTask).Scan(&unchanged).Error)
				assert.True(t, unchanged, "任务已有字段必须逐项保留")
				require.NoError(t, db.Raw("SELECT (to_jsonb(t) - 'last_used_step') = ?::jsonb FROM two_fas t", oldTwoFA).Scan(&unchanged).Error)
				assert.True(t, unchanged, "2FA 已有字段必须逐项保留")
				var task Task
				require.NoError(t, db.First(&task).Error)
				assert.False(t, task.SettlePending)
				assert.Zero(t, task.SettleTargetQuota)
				var twoFA TwoFA
				require.NoError(t, db.First(&twoFA).Error)
				assert.Zero(t, twoFA.LastUsedStep)
				assert.True(t, twoFA.IsEnabled)
				// 迁移后历史记录继续通过真实并发认领路径。
				code, err := totp.GenerateCode(twoFA.Secret, time.Now().UTC())
				require.NoError(t, err)
				pgClaimTOTP(t, twoFA, code)
			}
			// 绕过 GORM 零值写入，独立验证数据库列默认值。
			require.NoError(t, db.Exec("INSERT INTO tasks (task_id) VALUES (?)", "default-task").Error)
			key, err := totp.Generate(totp.GenerateOpts{Issuer: "pgintegration", AccountName: "default"})
			require.NoError(t, err)
			require.NoError(t, db.Exec("INSERT INTO two_fas (user_id, secret) VALUES (?, ?)", 456, key.Secret()).Error)
			var task Task
			require.NoError(t, db.Where("task_id = ?", "default-task").First(&task).Error)
			assert.False(t, task.SettlePending)
			assert.Zero(t, task.SettleTargetQuota)
			var twoFA TwoFA
			require.NoError(t, db.Where("user_id = ?", 456).First(&twoFA).Error)
			assert.Zero(t, twoFA.LastUsedStep)
			duplicate := TwoFA{UserId: 456, Secret: "synthetic-default-seed"}
			assert.Error(t, db.Create(&duplicate).Error, "迁移后用户唯一约束仍生效")
			code, err := totp.GenerateCode(twoFA.Secret, time.Now().UTC())
			require.NoError(t, err)
			pgClaimTOTP(t, twoFA, code)
		})
	}
}
