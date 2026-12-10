package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func adminInfoOf(t *testing.T, other *model.LogOther) map[string]any {
	t.Helper()
	snapshot := other.Snapshot()
	raw, ok := snapshot["admin_info"]
	require.True(t, ok, "the log should carry an admin-only section")
	adminInfo, ok := raw.(map[string]any)
	require.True(t, ok, "admin_info should be an object, got %T", raw)
	return adminInfo
}

func userAgentContext(userAgent string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	if userAgent != "" {
		c.Request.Header.Set("User-Agent", userAgent)
	}
	return c
}

// The console shows the client that sent a request next to the endpoint, so the
// relay has to keep the User-Agent with the log.
func TestAppendRelayLogAdminInfoRecordsTheUserAgent(t *testing.T) {
	other := model.NewLogOther()

	AppendRelayLogAdminInfo(userAgentContext("claude-cli/2.1.98 (external, cli)"), nil, other)

	assert.Equal(t, "claude-cli/2.1.98 (external, cli)", adminInfoOf(t, other)["user_agent"])
}

// A request without a User-Agent must not create an empty cell, and a huge one
// must not bloat every log row.
func TestAppendRelayLogAdminInfoBoundsTheUserAgent(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		other := model.NewLogOther()
		AppendRelayLogAdminInfo(userAgentContext(""), nil, other)
		_, present := adminInfoOf(t, other)["user_agent"]
		assert.False(t, present)
	})
	t.Run("padded", func(t *testing.T) {
		other := model.NewLogOther()
		AppendRelayLogAdminInfo(userAgentContext("   "+"codex_cli_rs/0.160 "+strings.Repeat("x", 400)+"   "), nil, other)
		userAgent := adminInfoOf(t, other)["user_agent"].(string)
		assert.LessOrEqual(t, len(userAgent), loggedUserAgentMaxBytes)
		assert.True(t, strings.HasPrefix(userAgent, "codex_cli_rs/0.160 "), userAgent)
		assert.NotContains(t, userAgent, "  ", "the value is trimmed")
	})
	t.Run("multibyte tail", func(t *testing.T) {
		other := model.NewLogOther()
		// A cut through a multi-byte rune must not leave invalid UTF-8 behind.
		AppendRelayLogAdminInfo(userAgentContext(strings.Repeat("客", 200)), nil, other)
		userAgent := adminInfoOf(t, other)["user_agent"].(string)
		assert.LessOrEqual(t, len(userAgent), loggedUserAgentMaxBytes)
		assert.NotContains(t, userAgent, "\uFFFD")
		for _, r := range userAgent {
			require.NotEqual(t, rune(0xFFFD), r)
		}
	})
}

// The User-Agent is a diagnostic: it must not reach the customer-facing view.
func TestAppendRelayLogAdminInfoKeepsTheUserAgentAdminOnly(t *testing.T) {
	other := model.NewLogOther()

	AppendRelayLogAdminInfo(userAgentContext("codex_cli_rs/0.160"), nil, other)

	assert.NotContains(t, other.Snapshot(), "user_agent", "top-level keys are public")
	assert.Equal(t, "codex_cli_rs/0.160", adminInfoOf(t, other)["user_agent"])
}

func clientContext(userAgent, country string) *gin.Context {
	c := userAgentContext(userAgent)
	c.Request.RemoteAddr = "203.0.113.9:51000"
	if country != "" {
		c.Request.Header.Set("Cf-Ipcountry", country)
	}
	return c
}

// Abuse investigations need the caller's address and origin on every request
// log, whether or not the customer turned on IP logging for themselves.
func TestAppendRelayLogAdminInfoRecordsClientIPAndCountry(t *testing.T) {
	other := model.NewLogOther()

	AppendRelayLogAdminInfo(clientContext("OpenAI/Python 3.66.0", "CN"), nil, other)

	info := adminInfoOf(t, other)
	assert.Equal(t, "203.0.113.9", info["client_ip"])
	assert.Equal(t, "CN", info["client_country"])
	_, flagged := info["no_user_agent"]
	assert.False(t, flagged, "a request with a User-Agent is not flagged")
	snapshot := other.Snapshot()
	assert.NotContains(t, snapshot, "client_ip", "top-level keys are public")
	assert.NotContains(t, snapshot, "client_country")
}

// A script that strips the User-Agent header leaves an explicit marker instead
// of an empty cell, so admins can filter for it.
func TestAppendRelayLogAdminInfoFlagsMissingUserAgent(t *testing.T) {
	for _, ua := range []string{"", "   "} {
		other := model.NewLogOther()
		AppendRelayLogAdminInfo(clientContext(ua, ""), nil, other)
		info := adminInfoOf(t, other)
		assert.Equal(t, true, info["no_user_agent"], "ua=%q", ua)
		_, hasUA := info["user_agent"]
		assert.False(t, hasUA)
		_, hasCountry := info["client_country"]
		assert.False(t, hasCountry, "no Cloudflare header, no country")
	}
}

// Cloudflare's placeholder countries and junk values are not recorded.
func TestAppendRelayLogAdminInfoIgnoresBogusCountry(t *testing.T) {
	for _, country := range []string{"XX", "T1", "cn<script>", "CHN"} {
		other := model.NewLogOther()
		AppendRelayLogAdminInfo(clientContext("x", country), nil, other)
		got, has := adminInfoOf(t, other)["client_country"]
		if country == "T1" {
			assert.Equal(t, "T1", got, "Tor exit is useful and kept")
			continue
		}
		assert.False(t, has, "country=%q got %v", country, got)
	}
}
