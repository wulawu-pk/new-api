package relay

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/pkg/pbt"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// ============================================================================
// 1. Gemini Channels Reject /v1/messages (Claude Format Guard)
//    (commit e36f5a3f)
// ============================================================================

func TestPBT_ClaudeFormatChannelGuard(t *testing.T) {
	require.NoError(t, i18n.Init())
	prevMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(prevMode) })

	knownChannels := []int{
		constant.ChannelTypeOpenAI,
		constant.ChannelTypeAnthropic,
		constant.ChannelTypeAws,
		constant.ChannelTypeGemini,
		constant.ChannelTypeDeepSeek,
		constant.ChannelTypeVertexAi,
		constant.ChannelTypeAzure,
		constant.ChannelTypeOpenRouter,
		constant.ChannelTypeCodex,
	}

	pbt.ForAll(t, "claude_format_supported_channel_predicate", 250, func(r *rand.Rand) int {
		if r.IntN(2) == 0 {
			return pbt.Pick(r, knownChannels...)
		}
		return pbt.IntRange(r, -5, 100)
	}, nil, func(chType int) error {
		got := claudeFormatSupportedByChannel(chType)
		want := chType != constant.ChannelTypeGemini
		if got != want {
			return fmt.Errorf("claudeFormatSupportedByChannel(%d)=%v, want %v", chType, got, want)
		}
		return nil
	})

	pbt.ForAll(t, "claude_helper_rejects_gemini_channel", 120, func(r *rand.Rand) struct {
		Model      string
		AcceptLang string
		ChannelID  int
	} {
		return struct {
			Model      string
			AcceptLang string
			ChannelID  int
		}{
			Model:      pbt.Pick(r, "gemini-2.5-pro", "claude-sonnet-4-5", "model-"+pbt.AlphaNum(r, 3, 12)),
			AcceptLang: pbt.Pick(r, "", "en-US", "zh-CN", "ja-JP"),
			ChannelID:  pbt.IntRange(r, 1, 10000),
		}
	}, nil, func(tc struct {
		Model      string
		AcceptLang string
		ChannelID  int
	}) error {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		if tc.AcceptLang != "" {
			c.Request.Header.Set("Accept-Language", tc.AcceptLang)
		}
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
		common.SetContextKey(c, constant.ContextKeyChannelId, tc.ChannelID)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.Model)

		info := &relaycommon.RelayInfo{
			ChannelMeta:     &relaycommon.ChannelMeta{},
			OriginModelName: tc.Model,
			RelayMode:       relayconstant.Path2RelayMode("/v1/messages"),
		}
		apiErr := ClaudeHelper(c, info)
		if apiErr == nil {
			return fmt.Errorf("expected error for Gemini channel on /v1/messages, got nil")
		}
		if apiErr.StatusCode != http.StatusBadRequest {
			return fmt.Errorf("status=%d, want 400", apiErr.StatusCode)
		}
		if apiErr.GetErrorCode() != types.ErrorCodeInvalidRequest {
			return fmt.Errorf("error_code=%q, want %q", apiErr.GetErrorCode(), types.ErrorCodeInvalidRequest)
		}
		if !types.IsSkipRetryError(apiErr) {
			return fmt.Errorf("expected SkipRetry=true for Gemini /v1/messages rejection")
		}
		if apiErr.Error() == "" {
			return fmt.Errorf("expected non-empty error message")
		}
		return nil
	})
}

// ============================================================================
// 2. Param Override Error Classification Invariant
// ============================================================================

func TestPBT_ParamOverrideErrorClassification(t *testing.T) {
	type errCase struct {
		Kind    int // 0=request value error, 1=wrapped request value error, 2=config error
		Message string
	}

	pbt.ForAll(t, "param_override_error_classification", 150, func(r *rand.Rand) errCase {
		return errCase{
			Kind:    r.IntN(3),
			Message: "err-" + pbt.AlphaNum(r, 3, 20),
		}
	}, nil, func(tc errCase) error {
		var err error
		switch tc.Kind {
		case 0:
			err = &relaycommon.ParamOverrideRequestValueError{Err: errors.New(tc.Message)}
		case 1:
			err = fmt.Errorf("outer: %w", &relaycommon.ParamOverrideRequestValueError{Err: errors.New(tc.Message)})
		default:
			err = errors.New(tc.Message)
		}
		apiErr := newAPIErrorFromParamOverride(err)
		if apiErr == nil {
			return fmt.Errorf("got nil NewAPIError")
		}
		if !types.IsSkipRetryError(apiErr) {
			return fmt.Errorf("expected SkipRetry=true for kind=%d", tc.Kind)
		}
		if tc.Kind == 0 || tc.Kind == 1 {
			if apiErr.StatusCode != http.StatusBadRequest || apiErr.GetErrorCode() != types.ErrorCodeInvalidRequest || service.RelayErrorSource(apiErr) != "local" {
				return fmt.Errorf("request value error got status=%d code=%q source=%q, want 400/%q/local",
					apiErr.StatusCode, apiErr.GetErrorCode(), service.RelayErrorSource(apiErr), types.ErrorCodeInvalidRequest)
			}
		} else {
			if apiErr.GetErrorCode() != types.ErrorCodeChannelParamOverrideInvalid || service.RelayErrorSource(apiErr) != "channel" {
				return fmt.Errorf("config error got code=%q source=%q, want %q/channel",
					apiErr.GetErrorCode(), service.RelayErrorSource(apiErr), types.ErrorCodeChannelParamOverrideInvalid)
			}
		}
		return nil
	})
}
