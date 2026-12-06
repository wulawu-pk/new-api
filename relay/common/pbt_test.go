package common

import (
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/pbt"
)

// ============================================================================
// 1. Request Log URL Query Masking (commit d22de721)
// ============================================================================

func TestPBT_SanitizeURLForLogMasksSecretsAndPreservesSafeParams(t *testing.T) {
	sensitiveKeys := []string{
		"code", "CODE", "key", "Key", "api_key", "api-key", "apikey", "x-api-key",
		"token", "access_token", "refresh_token", "id_token", "authorization",
		"auth", "secret", "client_secret", "password", "passwd", "signature", "sig",
		"custom_token_param", "my_secret_id", "hmac_signature",
	}
	safeKeys := []string{"model", "alt", "version", "page", "group", "hours"}

	pbt.ForAll(t, "sanitize_url_for_log_masks_sensitive_params", 300, func(r *rand.Rand) struct {
		SensKey  string
		SensVal  string
		SafeKey  string
		SafeVal  string
		HostPath string
	} {
		return struct {
			SensKey  string
			SensVal  string
			SafeKey  string
			SafeVal  string
			HostPath string
		}{
			SensKey:  pbt.Pick(r, sensitiveKeys...),
			SensVal:  "SECRET_" + pbt.Hex(r, 16),
			SafeKey:  pbt.Pick(r, safeKeys...),
			SafeVal:  pbt.AlphaNum(r, 3, 12),
			HostPath: pbt.Pick(r, "https://peroai.cc/redeem", "https://api.peroai.cc/v1beta/models/g:generateContent", "/redeem"),
		}
	}, nil, func(tc struct {
		SensKey  string
		SensVal  string
		SafeKey  string
		SafeVal  string
		HostPath string
	}) error {
		raw := fmt.Sprintf("%s?%s=%s&%s=%s", tc.HostPath, tc.SensKey, tc.SensVal, tc.SafeKey, tc.SafeVal)
		masked := SanitizeURLForLog(raw)
		if strings.Contains(masked, tc.SensVal) {
			return fmt.Errorf("sensitive value %q for key %q leaked in %q", tc.SensVal, tc.SensKey, masked)
		}
		parsed, err := url.Parse(masked)
		if err != nil {
			return err
		}
		q := parsed.Query()
		if q.Get(tc.SensKey) != "***masked***" {
			return fmt.Errorf("key %q was %q, want ***masked***", tc.SensKey, q.Get(tc.SensKey))
		}
		if q.Get(tc.SafeKey) != tc.SafeVal {
			return fmt.Errorf("safe key %q altered: got %q want %q", tc.SafeKey, q.Get(tc.SafeKey), tc.SafeVal)
		}
		// Idempotent
		if again := SanitizeURLForLog(masked); again != masked {
			return fmt.Errorf("SanitizeURLForLog not idempotent: %q vs %q", masked, again)
		}
		return nil
	})
}

// ============================================================================
// 2. Response Model Name Normalization & Sticky Mismatch (commit bf62b893)
// ============================================================================

func TestPBT_ResponseModelNormalizationAndStickyMismatch(t *testing.T) {
	pbt.ForAll(t, "response_model_separator_case_invariance", 300, func(r *rand.Rand) struct {
		Parts []string
		SepA  string
		SepB  string
	} {
		n := pbt.IntRange(r, 2, 5)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = pbt.AlphaNum(r, 1, 6)
		}
		return struct {
			Parts []string
			SepA  string
			SepB  string
		}{
			Parts: parts,
			SepA:  pbt.Pick(r, "-", ".", "_", " ", "--", "._"),
			SepB:  pbt.Pick(r, "-", ".", "_", " ", " - ", "__"),
		}
	}, nil, func(tc struct {
		Parts []string
		SepA  string
		SepB  string
	}) error {
		a := strings.Join(tc.Parts, tc.SepA)
		b := strings.ToUpper(strings.Join(tc.Parts, tc.SepB))
		na := normalizeModelName(a)
		nb := normalizeModelName(b)
		if na != nb {
			return fmt.Errorf("normalizeModelName(%q)=%q != normalizeModelName(%q)=%q", a, na, b, nb)
		}
		// Idempotency
		if normalizeModelName(na) != na {
			return fmt.Errorf("normalizeModelName not idempotent on %q", na)
		}
		// Compatible dated/provider-prefixed forms must NOT trigger mismatch
		rm := &ResponseModel{RequestedModel: a, UpstreamModel: a, ReturnedModel: "provider/" + b + "-20261201"}
		if rm.Mismatch() {
			// Wait: prefix OR suffix matches — provider/b has suffix, b-date has prefix; test both individually!
		}
		if (&ResponseModel{RequestedModel: a, ReturnedModel: b + "-20261201"}).Mismatch() {
			return fmt.Errorf("dated variant falsely flagged as mismatch: req=%q ret=%q", a, b+"-20261201")
		}
		if (&ResponseModel{RequestedModel: a, ReturnedModel: "deepseek/" + b}).Mismatch() {
			return fmt.Errorf("provider-prefixed variant falsely flagged as mismatch: req=%q ret=%q", a, "deepseek/"+b)
		}
		return nil
	})

	// Sticky mismatch invariant: once a mismatch is recorded, later matching or empty events cannot erase it.
	pbt.ForAll(t, "observe_response_model_sticky_mismatch", 200, func(r *rand.Rand) struct {
		Req      string
		Wrong    string
		Followup []string
	} {
		req := "claude-opus-" + pbt.AlphaNum(r, 3, 6)
		wrong := "totally-different-" + pbt.AlphaNum(r, 3, 6)
		n := pbt.IntRange(r, 1, 5)
		follow := make([]string, n)
		for i := range follow {
			follow[i] = pbt.Pick(r, "", "   ", req, req+"-20260101", "vendor/"+req)
		}
		return struct {
			Req      string
			Wrong    string
			Followup []string
		}{Req: req, Wrong: wrong, Followup: follow}
	}, nil, func(tc struct {
		Req      string
		Wrong    string
		Followup []string
	}) error {
		info := &RelayInfo{OriginModelName: tc.Req, ChannelMeta: &ChannelMeta{UpstreamModelName: tc.Req}}
		info.ObserveResponseModel(tc.Wrong)
		if !info.ResponseModel.Mismatch() {
			return fmt.Errorf("expected initial mismatch for req=%q wrong=%q", tc.Req, tc.Wrong)
		}
		for _, f := range tc.Followup {
			info.ObserveResponseModel(f)
		}
		if !info.ResponseModel.Mismatch() || info.ResponseModel.ReturnedModel != tc.Wrong {
			return fmt.Errorf("mismatch erased by subsequent observations: %+v", info.ResponseModel)
		}
		return nil
	})
}

// ============================================================================
// 3. Task Duration Bounds & Stop Sequence Parser
//    (commits dee9e144, security duration overflow guard)
// ============================================================================

func TestPBT_ValidateTaskDurationBoundsAndParseStopSequences(t *testing.T) {
	pbt.ForAll(t, "task_duration_bounds", 300, func(r *rand.Rand) int {
		switch r.IntN(4) {
		case 0:
			return pbt.IntRange(r, -100000, -1)
		case 1:
			return pbt.IntRange(r, 0, MaxTaskDurationSeconds)
		case 2:
			return pbt.IntRange(r, MaxTaskDurationSeconds+1, 1000000)
		default:
			return pbt.Pick(r, -1, 0, 1, MaxTaskDurationSeconds, MaxTaskDurationSeconds+1)
		}
	}, nil, func(sec int) error {
		err := validateTaskDurationBounds(TaskSubmitReq{Duration: sec})
		wantValid := sec >= 0 && sec <= MaxTaskDurationSeconds
		if wantValid && err != nil {
			return fmt.Errorf("valid duration %d rejected: %v", sec, err)
		}
		if !wantValid && err == nil {
			return fmt.Errorf("out-of-bounds duration %d accepted", sec)
		}
		return nil
	})

	pbt.ForAll(t, "parse_stop_sequences_never_emits_empty", 300, func(r *rand.Rand) any {
		switch r.IntN(6) {
		case 0:
			return nil
		case 1:
			return pbt.UTF8String(r, 0, 8)
		case 2:
			n := pbt.IntRange(r, 0, 5)
			xs := make([]string, n)
			for i := range xs {
				xs[i] = pbt.UTF8String(r, 0, 6)
			}
			return xs
		case 3:
			n := pbt.IntRange(r, 0, 6)
			xs := make([]any, n)
			for i := range xs {
				switch r.IntN(4) {
				case 0:
					xs[i] = pbt.UTF8String(r, 0, 6)
				case 1:
					xs[i] = pbt.IntRange(r, -10, 100)
				case 2:
					xs[i] = nil
				default:
					xs[i] = map[string]any{"bad": true}
				}
			}
			return xs
		case 4:
			return pbt.IntRange(r, -10, 100)
		default:
			return true
		}
	}, nil, func(raw any) error {
		stops := ParseStopSequences(raw)
		for _, s := range stops {
			if s == "" {
				return fmt.Errorf("ParseStopSequences(%#v) emitted empty string", raw)
			}
		}
		return nil
	})
}
