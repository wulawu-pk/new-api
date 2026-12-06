package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/QuantumNous/new-api/pkg/pbt"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

// ============================================================================
// 1. Gemini Native Public Schema Allow-list & Alias Handling
//    (commits 8af5304d, 64b36a7c)
// ============================================================================

func genDirtyGeminiBody(r *rand.Rand) []byte {
	argsObj := pbt.RandomJSONObject(r, 1, 1, 3)
	textRaw, _ := json.Marshal(pbt.UTF8String(r, 0, 15))
	blockReason := pbt.Pick(r, "SAFETY", "BLOCKLIST", "PROHIBITED_CONTENT", "OTHER", "SUPERGPT_INTERNAL_BLOCK", "upstream custom reason "+pbt.AlphaNum(r, 3, 8))
	blockRaw, _ := json.Marshal(blockReason)

	promptKey := pbt.Pick(r, "promptTokenCount", "prompt_token_count")
	candKey := pbt.Pick(r, "candidatesTokenCount", "candidates_token_count")
	usageKey := pbt.Pick(r, "usageMetadata", "usage_metadata")

	var entries []pbt.RawObjectEntry
	entries = append(entries,
		pbt.RawObjectEntry{
			Key: "candidates",
			Raw: []byte(fmt.Sprintf(`[{"content":{"role":"model","parts":[{"text":%s,"thoughtSignature":"sigA","secret_part":1},{"functionCall":{"name":"fn","args":%s,"leak_fc":2}}]},"finishReason":"STOP","index":0,"upstream_cand_meta":"leak"}]`,
				string(textRaw), string(argsObj))),
		},
		pbt.RawObjectEntry{
			Key: "promptFeedback",
			Raw: []byte(fmt.Sprintf(`{"blockReason":%s,"secret_fb":"leak"}`, string(blockRaw))),
		},
		pbt.RawObjectEntry{
			Key: usageKey,
			Raw: []byte(fmt.Sprintf(`{%q:%d,%q:%d,"totalTokenCount":100,"unit":"billing_units","promptTokensDetails":[{"modality":"TEXT","tokenCount":5}],"billing_usage":{"cost":1}}`,
				promptKey, pbt.IntRange(r, 1, 500), candKey, pbt.IntRange(r, 1, 500))),
		},
		pbt.RawObjectEntry{Key: "modelVersion", Raw: []byte(`"models/gemini-4-neon"`)},
		pbt.RawObjectEntry{Key: "responseId", Raw: []byte(`"resp_` + pbt.AlphaNum(r, 4, 10) + `"`)},
		pbt.RawObjectEntry{Key: "billing_usage", Raw: []byte(`{"input_tokens":10,"unit":"billing_units"}`)},
		pbt.RawObjectEntry{Key: "turnToken", Raw: []byte(`"v1_secret_turn_token"`)},
		pbt.RawObjectEntry{Key: "k_" + pbt.AlphaNum(r, 2, 8), Raw: pbt.RandomJSONValue(r, 1)},
	)
	return pbt.BuildRawJSONObject(entries)
}

func TestPBT_SanitizeNativeGeminiBody(t *testing.T) {
	allowedTop := geminiResponseKeys(true)
	pbt.ForAll(t, "gemini_native_allowlist", 300, genDirtyGeminiBody, nil, func(body []byte) error {
		orig := append([]byte(nil), body...)
		out := sanitizeNativeGeminiBody(body)
		if !bytes.Equal(body, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON output: %s", out)
		}
		parsed := gjson.ParseBytes(out)
		var checkErr error
		parsed.ForEach(func(k, _ gjson.Result) bool {
			if _, ok := allowedTop[k.String()]; !ok {
				checkErr = fmt.Errorf("disallowed top-level key %q survived", k.String())
				return false
			}
			return true
		})
		if checkErr != nil {
			return checkErr
		}
		// Forbidden upstream fields must never survive
		for _, path := range []string{"billing_usage", "turnToken", "usageMetadata.unit", "usageMetadata.promptTokensDetails", "usageMetadata.billing_usage", "candidates.0.upstream_cand_meta", "candidates.0.content.parts.0.secret_part", "promptFeedback.secret_fb"} {
			if parsed.Get(path).Exists() {
				return fmt.Errorf("forbidden field %q survived in %s", path, out)
			}
		}
		// blockReason must be one of Google's documented enum values
		if br := parsed.Get("promptFeedback.blockReason"); br.Exists() {
			if !publicBlockReasons[br.String()] {
				return fmt.Errorf("undocumented blockReason %q survived", br.String())
			}
		}
		// Customer functionCall.args must be preserved verbatim
		origArgs := gjson.GetBytes(orig, "candidates.0.content.parts.1.functionCall.args").Raw
		gotArgs := parsed.Get("candidates.0.content.parts.1.functionCall.args").Raw
		if origArgs != gotArgs {
			return fmt.Errorf("functionCall.args altered: got %s want %s", gotArgs, origArgs)
		}
		// Idempotency
		if out2 := sanitizeNativeGeminiBody(out); !bytes.Equal(out, out2) {
			return fmt.Errorf("sanitizeNativeGeminiBody not idempotent:\n1: %s\n2: %s", out, out2)
		}
		return nil
	})
}

func TestPBT_PrepareGeminiDocumentAmbiguousAndErrorEnvelopes(t *testing.T) {
	// Ambiguous snake/camel duplicates must always be rejected.
	pbt.ForAll(t, "gemini_reject_ambiguous_aliases", 200, func(r *rand.Rand) []byte {
		a := pbt.IntRange(r, 1, 100)
		b := pbt.IntRange(r, 1, 100)
		return []byte(fmt.Sprintf(`{"usageMetadata":{"promptTokenCount":%d,"prompt_token_count":%d}}`, a, b))
	}, nil, func(body []byte) error {
		_, err := prepareGeminiDocument(body)
		if err == nil {
			return fmt.Errorf("ambiguous alias document was accepted: %s", body)
		}
		if !err.IsUpstream() {
			return fmt.Errorf("error must be marked upstream")
		}
		return nil
	})

	// Error envelope inside 2xx Gemini response must always become a marked upstream error.
	pbt.ForAll(t, "gemini_envelope_error_marked_upstream", 200, func(r *rand.Rand) struct {
		Code int
		Msg  string
	} {
		return struct {
			Code int
			Msg  string
		}{
			Code: pbt.Pick(r, 0, 200, 400, 403, 429, 500, 503, 999),
			Msg:  pbt.UTF8String(r, 0, 24),
		}
	}, nil, func(tc struct {
		Code int
		Msg  string
	}) error {
		msgRaw, _ := json.Marshal(tc.Msg)
		body := []byte(fmt.Sprintf(`{"error":{"code":%d,"message":%s,"status":"INTERNAL"}}`, tc.Code, msgRaw))
		_, err := prepareGeminiDocument(body)
		if err == nil {
			return fmt.Errorf("error envelope was not caught")
		}
		if !err.IsUpstream() {
			return fmt.Errorf("error envelope not marked upstream")
		}
		if err.StatusCode < 400 || err.StatusCode > 599 {
			return fmt.Errorf("status code %d out of 400..599", err.StatusCode)
		}
		return nil
	})
}

func TestPBT_PublicGeminiUsageStripsInternalFields(t *testing.T) {
	pbt.ForAll(t, "gemini_public_usage_scrub", 200, func(r *rand.Rand) dto.Usage {
		return dto.Usage{
			PromptTokens:     pbt.IntRange(r, 0, 10000),
			CompletionTokens: pbt.IntRange(r, 0, 10000),
			TotalTokens:      pbt.IntRange(r, 0, 20000),
			UsageSemantic:    "gemini",
			UsageSource:      "upstream",
			BillingUsage:     &dto.BillingUsage{Source: "gemini"},
			PromptTokensDetails: dto.InputTokenDetails{
				CachedTokens: pbt.IntRange(r, 0, 500),
				TextTokens:   pbt.IntRange(r, 1, 500),
				AudioTokens:  pbt.IntRange(r, 1, 500),
				ImageTokens:  pbt.IntRange(r, 1, 500),
			},
			CompletionTokenDetails: dto.OutputTokenDetails{
				ReasoningTokens: pbt.IntRange(r, 0, 500),
				TextTokens:      pbt.IntRange(r, 1, 500),
				AudioTokens:     pbt.IntRange(r, 1, 500),
			},
		}
	}, nil, func(u dto.Usage) error {
		out := publicGeminiUsage(u)
		if out.BillingUsage != nil || out.UsageSemantic != "" || out.UsageSource != "" {
			return fmt.Errorf("internal fields survived: %+v", out)
		}
		if out.PromptTokensDetails.TextTokens != 0 || out.PromptTokensDetails.AudioTokens != 0 || out.PromptTokensDetails.ImageTokens != 0 {
			return fmt.Errorf("per-modality prompt details survived: %+v", out.PromptTokensDetails)
		}
		if out.PromptTokensDetails.CachedTokens != u.PromptTokensDetails.CachedTokens {
			return fmt.Errorf("cached_tokens changed")
		}
		if out.CompletionTokenDetails.ReasoningTokens != u.CompletionTokenDetails.ReasoningTokens {
			return fmt.Errorf("reasoning_tokens changed")
		}
		return nil
	})
}

func FuzzSanitizeNativeGeminiBody(f *testing.F) {
	f.Add([]byte(upstreamNativeBody))
	f.Add([]byte(`{"promptFeedback":{"blockReason":"CUSTOM_LEAK"},"turnToken":"x"}`))
	f.Add([]byte(`invalid`))
	f.Fuzz(func(t *testing.T, data []byte) {
		orig := append([]byte(nil), data...)
		out := sanitizeNativeGeminiBody(data)
		if !bytes.Equal(data, orig) {
			t.Fatal("input mutated")
		}
		if gjson.ValidBytes(data) && gjson.ParseBytes(data).IsObject() {
			if !gjson.ValidBytes(out) {
				t.Fatalf("invalid output JSON: %s", out)
			}
			if gjson.GetBytes(out, "billing_usage").Exists() || gjson.GetBytes(out, "turnToken").Exists() {
				t.Fatalf("leaked private key: %s", out)
			}
		}
	})
}
