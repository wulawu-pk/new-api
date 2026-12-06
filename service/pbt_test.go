package service

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/pkg/pbt"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// ============================================================================
// Upstream Error Neutralization & Identity Scrubbing
// (commits 02adca56, 9b2ed3a0, 64b36a7c)
// ============================================================================

func TestPBT_PublicUpstreamErrorNeverLeaksIdentityOrInternals(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	type errCase struct {
		Status   int
		ErrType  types.ErrorType
		Message  string
		Lang     string
		IsGemini bool
	}

	pbt.ForAll(t, "public_upstream_error_neutralization", 400, func(r *rand.Rand) errCase {
		word := pbt.Pick(r, upstreamIdentityWords...)
		status := pbt.Pick(r, 400, 401, 402, 403, 404, 408, 422, 429, 500, 502, 503, 504, 520, 524, 529, 599)
		errType := pbt.Pick(r,
			types.ErrorTypeOpenAIError,
			types.ErrorTypeClaudeError,
			types.ErrorTypeGeminiError,
			types.ErrorTypeUpstreamError,
		)
		var msg string
		switch r.IntN(5) {
		case 0:
			msg = fmt.Sprintf("Failed via %s at https://api.supergpt.dev/v1/chat (request id: req_%s)", word, pbt.AlphaNum(r, 24, 30))
		case 1:
			msg = fmt.Sprintf("<!DOCTYPE html><html><title>502 %s</title><body>Error</body></html>", word)
		case 2:
			msg = fmt.Sprintf("Contact ops@upstream-relay.dev regarding %s failure", word)
		case 3:
			msg = fmt.Sprintf("Upstream %s rejected request: %s", word, pbt.UTF8String(r, 0, 30))
		default:
			msg = fmt.Sprintf("Invalid param x: see https://docs.secret-upstream.example/err trace=%s", pbt.AlphaNum(r, 26, 36))
		}
		return errCase{
			Status:   status,
			ErrType:  errType,
			Message:  msg,
			Lang:     pbt.Pick(r, "zh-CN", "en-US"),
			IsGemini: errType == types.ErrorTypeGeminiError,
		}
	}, nil, func(tc errCase) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		path := "/v1/chat/completions"
		if tc.IsGemini {
			path = "/v1beta/models/gemini-4-neon:generateContent"
		}
		c.Request = httptest.NewRequest(http.MethodPost, path, nil)
		c.Request.Header.Set("Accept-Language", tc.Lang)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-6.2-astra")

		apiErr := types.NewOpenAIError(errors.New(tc.Message), types.ErrorCodeBadResponseStatusCode, tc.Status)
		apiErr.MarkUpstream()

		public := PublicUpstreamError(c, apiErr)
		if public == nil {
			return fmt.Errorf("PublicUpstreamError returned nil")
		}
		outMsg := public.Error()
		lower := strings.ToLower(outMsg)

		// 1. Must NEVER leak upstream URLs, emails, HTML, or upstream brand/internal words.
		if upstreamURLPattern.MatchString(outMsg) {
			return fmt.Errorf("leaked URL in %q", outMsg)
		}
		if upstreamEmailPattern.MatchString(outMsg) {
			return fmt.Errorf("leaked email in %q", outMsg)
		}
		if upstreamHTMLPattern.MatchString(outMsg) {
			return fmt.Errorf("leaked HTML in %q", outMsg)
		}
		for _, w := range []string{"supergpt", "sub2api", "cloudflare", "cf-ray", "origin web server", "kiro", "ccmax", "号池", "上游", "渠道", "secret-upstream"} {
			if strings.Contains(lower, w) {
				return fmt.Errorf("leaked upstream brand/internal word %q in %q (input=%q status=%d)", w, outMsg, tc.Message, tc.Status)
			}
		}
		// Any upstream text containing an identity word must NEVER survive scrubUpstreamText directly.
		if tc.Status == 400 && !tc.IsGemini {
			if _, kept := scrubUpstreamText("upstream mentions " + pbt.Pick(rand.New(rand.NewPCG(1, 2)), upstreamIdentityWords...)); kept {
				return fmt.Errorf("scrubUpstreamText kept a message with identity word")
			}
		}

		// 2. Status code neutralization invariants:
		// 401/402/403 must become 503 (never reveal upstream auth/billing issues).
		if tc.Status == 401 || tc.Status == 402 || tc.Status == 403 {
			if public.StatusCode != http.StatusServiceUnavailable {
				return fmt.Errorf("upstream status %d became %d, want 503", tc.Status, public.StatusCode)
			}
		}
		// Cloudflare 524 must become standard 504.
		if tc.Status == 524 && public.StatusCode != http.StatusGatewayTimeout {
			return fmt.Errorf("status 524 became %d, want 504", public.StatusCode)
		}
		// Non-standard 52x / >511 must become 502.
		if tc.Status > 511 && tc.Status != 524 && public.StatusCode != http.StatusBadGateway {
			return fmt.Errorf("status %d became %d, want 502", tc.Status, public.StatusCode)
		}

		// 3. Idempotent: calling PublicUpstreamError a second time returns exact same pointer.
		if second := PublicUpstreamError(c, public); second != public {
			return fmt.Errorf("PublicUpstreamError not idempotent")
		}
		return nil
	})
}

func TestPBT_PublicUpstreamErrorLeavesLocalErrorsUntouched(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	localCodes := make([]types.ErrorCode, 0, len(localErrorCodes))
	for code := range localErrorCodes {
		localCodes = append(localCodes, code)
	}

	pbt.ForAll(t, "local_errors_untouched", 200, func(r *rand.Rand) struct {
		Code   types.ErrorCode
		Status int
		Msg    string
	} {
		return struct {
			Code   types.ErrorCode
			Status int
			Msg    string
		}{
			Code:   pbt.Pick(r, localCodes...),
			Status: pbt.Pick(r, 400, 401, 403, 429, 500),
			Msg:    "local message " + pbt.AlphaNum(r, 4, 16),
		}
	}, nil, func(tc struct {
		Code   types.ErrorCode
		Status int
		Msg    string
	}) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		err := types.NewOpenAIError(errors.New(tc.Msg), tc.Code, tc.Status)
		got := PublicUpstreamError(c, err)
		if got != err {
			return fmt.Errorf("local error code=%s was rewritten", tc.Code)
		}
		return nil
	})
}
