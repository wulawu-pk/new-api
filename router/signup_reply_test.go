package router

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Each case needs a fresh in-memory rate-limit bucket, even with -count.
var signupClientID atomic.Uint32

func TestSignupPublicReply(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	global, critical, redis := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable, common.RedisEnabled
	limit, duration := common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	register, turnstile, size := common.RegisterEnabled, common.TurnstileCheckEnabled, constant.AnonymousRequestBodyLimitKB
	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable, common.RedisEnabled = global, critical, redis
		common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = limit, duration
		common.RegisterEnabled, common.TurnstileCheckEnabled, constant.AnonymousRequestBodyLimitKB = register, turnstile, size
	})
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable, common.RedisEnabled = true, false, false
	common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = 3, 60
	common.RegisterEnabled, constant.AnonymousRequestBodyLimitKB = true, 1
	r := gin.New()
	r.Use(middleware.I18n())
	SetApiRouter(r)
	const zh = `{"code":"SIGNUP_NOT_COMPLETED","message":"注册未完成，请稍后重试。","success":false}`
	const en = `{"code":"SIGNUP_NOT_COMPLETED","message":"Registration could not be completed. Please try again later.","success":false}`
	const signup, verify = "/api/user/register", "/api/verification"
	for _, tc := range []struct {
		name, path, lang string
		challenge        bool
		size, status     int
		want             string
	}{
		{"invalid input", signup, "zh-CN", false, 0, 200, zh},
		{"body limit", signup, "en", false, 1025, 200, en},
		{"challenge", signup, "zh-CN", true, 0, 200, zh},
		{"global limit", signup, "en", false, 0, 429, en},
		{"invalid address", verify, "en", false, 0, 200, en},
		{"mail challenge", verify, "zh-CN", true, 0, 200, zh},
		{"mail limit", verify, "en", false, 0, 429, en},
		{"login unchanged", "/api/user/login", "en", true, 0, 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.TurnstileCheckEnabled = tc.challenge
			method := http.MethodPost
			if tc.path == verify {
				method = http.MethodGet
			}
			req := httptest.NewRequest(method, tc.path, bytes.NewReader(make([]byte, tc.size)))
			req.RemoteAddr = fmt.Sprintf("[2001:db8::%x]:1234", signupClientID.Add(1))
			req.Header.Set("Accept-Language", tc.lang)
			if tc.challenge {
				req.Header.Set("Accept-Encoding", "gzip")
			}
			if tc.status == http.StatusTooManyRequests {
				budget := common.GlobalApiRateLimitNum
				if tc.path == verify {
					budget = middleware.EmailVerificationMaxRequests
				}
				for range budget {
					warmup := httptest.NewRecorder()
					r.ServeHTTP(warmup, req.Clone(req.Context()))
					require.Equal(t, http.StatusOK, warmup.Code)
				}
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code)
			if tc.name == "global limit" {
				require.Equal(t, "60", w.Header().Get("Retry-After"))
			}
			body := w.Body.Bytes()
			if tc.challenge {
				z, err := gzip.NewReader(w.Body)
				require.NoError(t, err)
				defer z.Close()
				body, err = io.ReadAll(z)
				require.NoError(t, err)
			}
			if tc.want == "" {
				require.True(t, bytes.Contains(body, []byte("Turnstile token is empty")))
				return
			}
			require.True(t, string(body) == tc.want, "expected only the public signup failure")
		})
	}
}
