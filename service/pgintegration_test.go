//go:build pgintegration

package service

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"sync"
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
	config.RuntimeParams["statement_timeout"] = "20000"
	config.RuntimeParams["lock_timeout"] = "15000"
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
	// 同时持有 20 条真实连接，验证每个后端的 schema，避免会话级 SET 泄漏。
	type connectionResult struct {
		connection *sql.Conn
		schema     string
		backend    int
		err        error
	}
	results := make([]connectionResult, 20)
	var group sync.WaitGroup
	for i := range results {
		group.Go(func() {
			result := &results[i]
			result.connection, result.err = pool.Conn(ctx)
			if result.err == nil {
				result.err = result.connection.QueryRowContext(ctx, "SELECT current_schema(), pg_backend_pid()").Scan(&result.schema, &result.backend)
			}
		})
	}
	group.Wait()
	defer func() {
		for _, result := range results {
			if result.connection != nil {
				assert.NoError(t, result.connection.Close())
			}
		}
	}()
	backends := make(map[int]bool)
	for _, result := range results {
		require.NoError(t, result.err)
		require.Equal(t, schema, result.schema)
		backends[result.backend] = true
	}
	require.Len(t, backends, 20)
	require.Zero(t, pool.Stats().MaxOpenConnections, "保留默认多连接池")
	if len(models) > 0 {
		require.NoError(t, db.AutoMigrate(models...))
	}
	return db
}
