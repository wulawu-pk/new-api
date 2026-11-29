package middleware

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setReadOnlyQueryBudget 临时改写只读查询限流的取值，测试结束后还原。
func setReadOnlyQueryBudget(t *testing.T, enabled bool, num int, duration int64) {
	t.Helper()
	prevEnable := common.ReadOnlyQueryRateLimitEnable
	prevNum := common.ReadOnlyQueryRateLimitNum
	prevDuration := common.ReadOnlyQueryRateLimitDuration
	common.ReadOnlyQueryRateLimitEnable = enabled
	common.ReadOnlyQueryRateLimitNum = num
	common.ReadOnlyQueryRateLimitDuration = duration
	t.Cleanup(func() {
		common.ReadOnlyQueryRateLimitEnable = prevEnable
		common.ReadOnlyQueryRateLimitNum = prevNum
		common.ReadOnlyQueryRateLimitDuration = prevDuration
	})
}

// 只读查询（额度、Key 维度的用量日志）换成了自己的桶：按 Key 轮询额度的客户端
// 用光这个桶之后，登录那套 20 次/20 分钟的限制不能被牵连。
func TestReadOnlyQueryRateLimitUsesItsOwnBudget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer, _ := useRateLimitMiniRedis(t)
	setReadOnlyQueryBudget(t, true, 3, 90)
	previousCriticalEnabled := common.CriticalRateLimitEnable
	common.CriticalRateLimitEnable = true
	t.Cleanup(func() { common.CriticalRateLimitEnable = previousCriticalEnabled })

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/usage", ReadOnlyQueryRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	router.GET("/critical", CriticalRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	remoteAddr := "192.0.2.44:5555"
	for i := 0; i < 3; i++ {
		assert.Equal(t, http.StatusOK, performRateLimitRequest(router, "/usage", remoteAddr).Code)
	}

	blocked := performRateLimitRequest(router, "/usage", remoteAddr)
	assert.Equal(t, http.StatusTooManyRequests, blocked.Code)
	assert.Equal(t, "90", blocked.Header().Get("Retry-After"))

	queryCount, err := redisServer.Get(redisIPRateLimitKey("RQ", "192.0.2.44"))
	require.NoError(t, err)
	assert.Equal(t, "4", queryCount)

	// 额度查询撞上限后，登录 / 会话刷新仍然可以正常发起。
	assert.Equal(t, http.StatusOK, performRateLimitRequest(router, "/critical", remoteAddr).Code)
	criticalCount, err := redisServer.Get(redisIPRateLimitKey("CT", "192.0.2.44"))
	require.NoError(t, err)
	assert.Equal(t, "1", criticalCount)
}

// 默认额度必须明显宽于登录那套（20 次 / 20 分钟），否则按 Key 轮询额度的客户端
// 一开始用就会撞墙——这正是这次要修的故障。
func TestReadOnlyQueryRateLimitDefaultIsWiderThanCritical(t *testing.T) {
	assert.Greater(t, common.ReadOnlyQueryRateLimitNum, common.CriticalRateLimitNum*10)
	assert.Positive(t, common.ReadOnlyQueryRateLimitDuration)
	// 换算成每分钟的额度也要高过登录桶，避免"次数大、窗口也大"的假宽松。
	assert.Greater(
		t,
		float64(common.ReadOnlyQueryRateLimitNum)/float64(common.ReadOnlyQueryRateLimitDuration),
		float64(common.CriticalRateLimitNum)/float64(common.CriticalRateLimitDuration),
	)
}

// 关掉开关时直接放行，方便紧急排障。
func TestReadOnlyQueryRateLimitCanBeDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_, _ = useRateLimitMiniRedis(t)
	setReadOnlyQueryBudget(t, false, 1, 60)

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/usage", ReadOnlyQueryRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	remoteAddr := "192.0.2.45:5555"
	for i := 0; i < 5; i++ {
		assert.Equal(t, http.StatusOK, performRateLimitRequest(router, "/usage", remoteAddr).Code)
	}
}
