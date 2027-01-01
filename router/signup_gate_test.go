package router

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Stub only the external database function and HTTP transport. The route
// chain, Turnstile response parsing and public response writer run normally.
type gatePool struct {
	ip string
	gorm.ConnPool
	t                                              *testing.T
	calls                                          []string
	decision, deviceDecision, reply, profile, lang string
}

func (p *gatePool) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	_, ok := ctx.Deadline()
	require.True(p.t, ok)
	require.Equal(p.t, "SELECT pero_gift_guard.signup_gate($1::text,$2::text,$3::text,$4::text,$5::text,$6::text)", query)
	stage := args[2].(string)
	p.calls = append(p.calls, stage)
	decision := p.decision
	if stage == "device" {
		require.Equal(p.t, []any{pgx.QueryExecModeExec, p.ip, "device", "", "", "abcdef1234567890", ""}, args)
		decision = p.deviceDecision
	} else {
		require.Equal(p.t, []any{pgx.QueryExecModeExec, p.ip, stage, p.profile, p.lang, "", ""}, args)
	}
	if decision == "error" {
		return p.ConnPool.QueryRowContext(ctx, "SELECT missing_column")
	}
	return p.ConnPool.QueryRowContext(ctx, "SELECT ?", decision)
}

func (p *gatePool) RoundTrip(req *http.Request) (*http.Response, error) {
	require.Equal(p.t, "https://challenges.cloudflare.com/turnstile/v0/siteverify", req.URL.String())
	p.calls = append(p.calls, "verify-token")
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(p.reply))}, nil
}

func TestSignupGate(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	p := &gatePool{ip: fmt.Sprintf("2001:db8::%x", signupClientID.Add(1)), ConnPool: conn, t: t, decision: "deny", profile: "edge/159", lang: "zh-cn"}
	db.Statement.ConnPool = p
	old, typ, enabled, client := model.DB, common.MainDatabaseType(), common.TurnstileCheckEnabled, http.DefaultClient
	t.Cleanup(func() {
		model.DB = old
		common.SetMainDatabaseType(typ)
		common.TurnstileCheckEnabled = enabled
		http.DefaultClient = client
	})
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	common.TurnstileCheckEnabled = true
	http.DefaultClient = &http.Client{Transport: p}
	r := gin.New()
	SetApiRouter(r)
	register, password, mail := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = true, true, true
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = register, password, mail
	})
	const success = `{"success":true,"hostname":"PEROAI.cc:443"}`
	const body = `{"username":"signup-user","password":"signup-test-password","device_id":" ABCDEF1234567890 ","device_fp":"invalid"}`
	request := func(handler http.Handler, method, host, path string) *httptest.ResponseRecorder {
		p.calls = nil
		req := httptest.NewRequest(method, "https://"+host+path+"?turnstile=test", strings.NewReader(body))
		req.RemoteAddr = "[" + p.ip + "]:1234"
		req.Header.Set("User-Agent", "Chrome/130.0 Edg/159.0")
		req.Header.Set("Accept-Language", "ZH-CN,en")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	p.reply = success
	rec := request(r, "GET", "peroai.cc", "/api/verification")
	require.Equal(t, []string{"verify"}, p.calls)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), "SIGNUP_NOT_COMPLETED")
	failure := rec.Body.String()
	// The second attempt reaches the gate; the third is rate-limited first.
	p.decision = "challenge"
	rec = request(r, "GET", "beta.peroai.cc", "/api/verification")
	require.Equal(t, []string{"verify", "verify-token"}, p.calls)
	require.Equal(t, failure, rec.Body.String())
	rec = request(r, "GET", "beta.peroai.cc", "/api/verification")
	require.Equal(t, 429, rec.Code)
	require.Empty(t, p.calls)
	require.Equal(t, failure, rec.Body.String())
	p.reply = `{"success":false}`
	request(r, "POST", "peroai.cc", "/api/user/login")
	require.Equal(t, []string{"verify-token"}, p.calls)
	probe := gin.New()
	probe.POST("/api/user/register", middleware.SignupReply(), middleware.SignupGate("register"), middleware.TurnstileCheck(), func(c *gin.Context) {
		if p.deviceDecision != "" && !middleware.SignupDeviceAllowed(c, "abcdef1234567890", "") {
			c.AbortWithStatusJSON(200, gin.H{"success": false})
			return
		}
		c.SetCookie("session", "test", 60, "/", "", true, true)
		c.JSON(200, gin.H{"success": true})
	})
	for _, tc := range []struct {
		name, decision, host, reply string
		enabled, passed             bool
	}{
		{"strict", "challenge", "PeroAI.cc:8443", success, true, true},
		{"alias", "challenge", "beta.peroai.cc", `{"success":true,"hostname":"beta.peroai.cc"}`, true, true},
		{"different site", "challenge", "beta.peroai.cc", success, true, false},
		{"untrusted site", "challenge", "other.test", `{"success":true,"hostname":"other.test"}`, true, false},
		{"empty hostname", "challenge", "peroai.cc", `{"success":true}`, true, false},
		{"invalid proof", "challenge", "peroai.cc", `{"success":false,"hostname":"peroai.cc"}`, true, false},
		{"disabled", "challenge", "peroai.cc", success, false, false},
		{"ordinary", "allow", "other.test", `{"success":true}`, true, true},
		{"high risk error", "error", "peroai.cc", success, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.t = t
			common.TurnstileCheckEnabled = tc.enabled
			p.decision, p.reply = tc.decision, tc.reply
			rec := request(probe, "POST", tc.host, "/api/user/register")
			expected := []string{"register"}
			if tc.enabled && tc.decision != "error" {
				expected = append(expected, "verify-token")
			}
			require.Equal(t, expected, p.calls)
			if tc.passed {
				require.Equal(t, `{"success":true}`, rec.Body.String())
				require.Len(t, rec.Result().Cookies(), 1)
			} else {
				require.Equal(t, failure, rec.Body.String())
				require.Empty(t, rec.Result().Cookies())
			}
		})
	}
	p.t = t
	common.TurnstileCheckEnabled = true
	p.decision = "allow"
	p.deviceDecision = "deny"
	p.reply = success
	rec = request(r, "POST", "peroai.cc", "/api/user/register")
	require.Equal(t, []string{"register", "verify-token", "device"}, p.calls)
	require.Equal(t, failure, rec.Body.String())

	for _, tc := range []struct {
		decision, host  string
		enabled, passed bool
	}{
		{"challenge", "peroai.cc", true, true},
		{"challenge", "beta.peroai.cc", true, false},
		{"challenge", "peroai.cc", false, false},
		{"deny", "peroai.cc", true, false},
		{"error", "peroai.cc", true, false},
	} {
		common.TurnstileCheckEnabled = tc.enabled
		p.deviceDecision = tc.decision
		rec = request(probe, "POST", tc.host, "/api/user/register")
		if tc.enabled {
			require.Equal(t, []string{"register", "verify-token", "device"}, p.calls)
		} else {
			require.Equal(t, []string{"register", "device"}, p.calls)
		}
		if tc.passed {
			require.Len(t, rec.Result().Cookies(), 1)
		} else {
			require.Equal(t, failure, rec.Body.String())
		}
	}
	p.deviceDecision = ""
	p.decision = "error"
	common.TurnstileCheckEnabled = true
	for _, tc := range []struct{ ua, marker, lang, profile, language string }{
		{"Chrome/110 Chromium/159.0", "", " EN-US ,zh", "chromium/159", "en-us"},
		{"Chrome/9", "", "es-419", "chrome/9", "es-419"},
		{"Chrome/12345", "", "bad_tag", "", ""},
		{"Chrome/1234.0", "Sec-Fetch-Mode", "zh-CN", "", "zh-cn"},
		{"Edg/159", "Sec-Ch-Ua", "01234567890123456", "", ""},
		{"python-requests/2", "", "é", "tool", ""},
		{"", "", "*", "tool", ""},
	} {
		p.calls = nil
		p.profile, p.lang = tc.profile, tc.language
		req := httptest.NewRequest("POST", "/api/user/register?turnstile=test", nil)
		req.RemoteAddr = "[" + p.ip + "]:1234"
		req.Header.Set("User-Agent", tc.ua)
		req.Header.Set("Accept-Language", tc.lang)
		if tc.marker != "" {
			req.Header.Set(tc.marker, "present")
		}
		rec = httptest.NewRecorder()
		probe.ServeHTTP(rec, req)
		if tc.profile == "" {
			require.Equal(t, []string{"register", "verify-token"}, p.calls)
			require.Len(t, rec.Result().Cookies(), 1)
		} else {
			require.Equal(t, []string{"register"}, p.calls)
			require.Empty(t, rec.Result().Cookies())
		}
	}
	for _, typ := range []common.DatabaseType{common.DatabaseTypeSQLite, common.DatabaseTypeMySQL, common.DatabaseTypePostgreSQL} {
		common.SetMainDatabaseType(typ)
		if typ == common.DatabaseTypePostgreSQL {
			model.DB = nil
		}
		rec = request(probe, "POST", "peroai.cc", "/api/user/register")
		require.Equal(t, []string{"verify-token"}, p.calls)
		require.Len(t, rec.Result().Cookies(), 1)
	}
}
