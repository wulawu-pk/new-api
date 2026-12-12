//go:build pgintegration

package service

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 每个用例通过连接启动参数设置 search_path，连接池内所有连接均使用独立 schema。
// 本包测试修改全局数据库句柄，因此调用方不得使用 t.Parallel。
func setupPGIntegration(t *testing.T, models ...any) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("PEROAI_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("未设置 PEROAI_PG_TEST_DSN，跳过 PostgreSQL 集成测试")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("无法解析 PEROAI_PG_TEST_DSN，连接详情已隐藏")
	}
	config.ConnectTimeout = 10 * time.Second
	config.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	config.RuntimeParams["statement_timeout"] = "90000"
	config.RuntimeParams["lock_timeout"] = "60000"
	admin := stdlib.OpenDB(*config)
	t.Cleanup(func() { assert.NoError(t, admin.Close()) })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := admin.PingContext(ctx); err != nil {
		t.Fatal("PostgreSQL 测试库连接失败，连接详情已隐藏")
	}
	schema := "t_" + strings.ReplaceAll(uuid.NewString(), "-", "_")
	_, err = admin.ExecContext(ctx, `CREATE SCHEMA "`+schema+`"`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := admin.Exec(`DROP SCHEMA "` + schema + `" CASCADE`)
		assert.NoError(t, err)
		var remaining int
		assert.NoError(t, admin.QueryRow("SELECT count(*) FROM pg_namespace WHERE nspname = $1", schema).Scan(&remaining))
		assert.Zero(t, remaining, "测试 schema 应已清理")
	})
	config.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*config)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableAutomaticPing: true})
	require.NoError(t, err)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	redisEnabled, redisClient := common.RedisEnabled, common.RDB
	batchEnabled := common.BatchUpdateEnabled
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	common.RedisEnabled, common.BatchUpdateEnabled = false, false

	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(mainType, logType)
		common.RedisEnabled, common.RDB = redisEnabled, redisClient
		common.BatchUpdateEnabled = batchEnabled

	})
	var version string
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s，schema %s", version, schema)
	var currentSchema string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&currentSchema).Error)
	require.Equal(t, schema, currentSchema)
	require.Zero(t, pool.Stats().MaxOpenConnections, "保留默认多连接池")
	if len(models) > 0 {
		// 结算、退款、补偿都在同一事务里写 billing_ledgers，所有涉及资金的用例都需要这张表。
		models = append(models, &model.BillingLedger{})
		require.NoError(t, db.AutoMigrate(models...))
	}
	return db
}
