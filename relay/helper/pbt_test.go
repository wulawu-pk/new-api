package helper

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/pbt"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// ============================================================================
// 1. Usage Allow-List Sanitization
//    (commits a5bab4b0, beb6191a, a49cd1b6, bbedf050, 49099b01)
// ============================================================================

var forbiddenUsageKeys = []string{
	"billing_usage", "provider_usage", "iterations", "cost", "unit",
	"cache_write_tokens", "cache_write_tokens_details", "cached_creation_tokens",
	"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens",
	"upstream_cost", "credit_used",
}

func checkSchemaKeys(obj gjson.Result, schema usageSchema, path string) error {
	var err error
	obj.ForEach(func(k, v gjson.Result) bool {
		name := k.String()
		child, ok := schema[name]
		if !ok {
			err = fmt.Errorf("disallowed key %s.%s survived in %s", path, name, obj.Raw)
			return false
		}
		if len(child) > 0 && v.IsObject() {
			if subErr := checkSchemaKeys(v, child, path+"."+name); subErr != nil {
				err = subErr
				return false
			}
		}
		return true
	})
	return err
}

func genDirtyChatUsagePayload(r *rand.Rand) []byte {
	makeUsage := func() []byte {
		var entries []pbt.RawObjectEntry
		entries = append(entries,
			pbt.RawObjectEntry{Key: "prompt_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 100000)))},
			pbt.RawObjectEntry{Key: "completion_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 50000)))},
			pbt.RawObjectEntry{Key: "total_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 150000)))},
		)
		if pbt.Bool(r) {
			// Inject non-OpenAI cache fields inside prompt_tokens_details (commit a5bab4b0)
			entries = append(entries, pbt.RawObjectEntry{
				Key: "prompt_tokens_details",
				Raw: []byte(`{"cached_tokens":42,"cache_write_tokens":10,"cache_creation_input_tokens":10,"cached_creation_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":5,"ttl_12h_tokens":5},"cached_tokens_details":{"text_tokens":12,"evil":99}}`),
			})
		}
		if pbt.Bool(r) {
			entries = append(entries, pbt.RawObjectEntry{Key: "prompt_cache_hit_tokens", Raw: []byte("7")})
			entries = append(entries, pbt.RawObjectEntry{Key: "prompt_cache_miss_tokens", Raw: []byte("3")})
		}
		for i := 0; i < pbt.IntRange(r, 1, 4); i++ {
			entries = append(entries, pbt.RawObjectEntry{
				Key: pbt.Pick(r, forbiddenUsageKeys...),
				Raw: pbt.RandomJSONValue(r, 1),
			})
		}
		return pbt.BuildRawJSONObject(entries)
	}

	var top []pbt.RawObjectEntry
	top = append(top,
		pbt.RawObjectEntry{Key: "id", Raw: []byte(`"chatcmpl-` + pbt.AlphaNum(r, 4, 8) + `"`)},
		pbt.RawObjectEntry{Key: "object", Raw: []byte(`"chat.completion"`)},
		pbt.RawObjectEntry{Key: "usage", Raw: makeUsage()},
	)
	// Sometimes include duplicate usage keys
	if pbt.Bool(r) {
		top = append(top, pbt.RawObjectEntry{Key: "usage", Raw: makeUsage()})
	}
	return pbt.BuildRawJSONObject(top)
}

func TestPBT_UsageSanitizersDropAllNonAllowlistedFields(t *testing.T) {
	// Compatible Chat usage allow-list
	pbt.ForAll(t, "compatible_chat_usage_allowlist", 300, genDirtyChatUsagePayload, nil, func(payload []byte) error {
		orig := append([]byte(nil), payload...)
		out := SanitizeCompatibleChatUsage(payload, nil)
		if !bytes.Equal(payload, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON output: %s", out)
		}
		var walkErr error
		gjson.ParseBytes(out).ForEach(func(k, v gjson.Result) bool {
			if k.String() == "usage" && v.IsObject() {
				if err := checkSchemaKeys(v, compatibleChatUsage, "usage"); err != nil {
					walkErr = err
					return false
				}
			}
			return true
		})
		if walkErr != nil {
			return walkErr
		}
		// Idempotent
		if out2 := SanitizeCompatibleChatUsage(out, nil); !bytes.Equal(out, out2) {
			return fmt.Errorf("SanitizeCompatibleChatUsage not idempotent")
		}
		return nil
	})

	// Strict Chat usage allow-list (also deduplicates usage key)
	pbt.ForAll(t, "strict_chat_usage_allowlist", 250, genDirtyChatUsagePayload, nil, func(payload []byte) error {
		orig := append([]byte(nil), payload...)
		out := SanitizeChatUsageBytes(payload)
		if !bytes.Equal(payload, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON output: %s", out)
		}
		usageCount := 0
		var walkErr error
		gjson.ParseBytes(out).ForEach(func(k, v gjson.Result) bool {
			if k.String() == "usage" {
				usageCount++
				if v.IsObject() {
					if err := checkSchemaKeys(v, chatUsage, "usage"); err != nil {
						walkErr = err
						return false
					}
				}
			}
			return true
		})
		if walkErr != nil {
			return walkErr
		}
		if usageCount > 1 {
			return fmt.Errorf("duplicate usage key survived (%d): %s", usageCount, out)
		}
		if out2 := SanitizeChatUsageBytes(out); !bytes.Equal(out, out2) {
			return fmt.Errorf("SanitizeChatUsageBytes not idempotent")
		}
		return nil
	})

	// Responses usage allow-list
	pbt.ForAll(t, "responses_usage_allowlist", 250, func(r *rand.Rand) []byte {
		var entries []pbt.RawObjectEntry
		entries = append(entries,
			pbt.RawObjectEntry{Key: "input_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 99999)))},
			pbt.RawObjectEntry{Key: "output_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 99999)))},
			pbt.RawObjectEntry{Key: "total_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 199998)))},
			pbt.RawObjectEntry{Key: "input_tokens_details", Raw: []byte(`{"cached_tokens":5,"cache_write_tokens":9,"cache_creation_input_tokens":8,"cache_write_tokens_details":{"ttl_30m_tokens":1}}`)},
			pbt.RawObjectEntry{Key: "output_tokens_details", Raw: []byte(`{"reasoning_tokens":3,"secret":1}`)},
		)
		for i := 0; i < pbt.IntRange(r, 1, 3); i++ {
			entries = append(entries, pbt.RawObjectEntry{
				Key: pbt.Pick(r, forbiddenUsageKeys...),
				Raw: pbt.RandomJSONValue(r, 1),
			})
		}
		return pbt.BuildRawJSONObject(entries)
	}, nil, func(raw []byte) error {
		orig := append([]byte(nil), raw...)
		out := SanitizeResponsesUsageObject(raw)
		if !bytes.Equal(raw, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON output: %s", out)
		}
		if err := checkSchemaKeys(gjson.ParseBytes(out), responsesUsage, "responses_usage"); err != nil {
			return err
		}
		if !bytes.Equal(out, SanitizeResponsesUsageObject(out)) {
			return fmt.Errorf("SanitizeResponsesUsageObject not idempotent")
		}
		return nil
	})

	// Claude usage allow-list (message + message_delta)
	pbt.ForAll(t, "claude_usage_allowlist", 250, func(r *rand.Rand) []byte {
		var u []pbt.RawObjectEntry
		u = append(u,
			pbt.RawObjectEntry{Key: "input_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 10000)))},
			pbt.RawObjectEntry{Key: "output_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 10000)))},
			pbt.RawObjectEntry{Key: "cache_creation", Raw: []byte(`{"ephemeral_5m_input_tokens":1,"ephemeral_1h_input_tokens":2,"secret":9}`)},
			pbt.RawObjectEntry{Key: "output_tokens_details", Raw: []byte(`{"thinking_tokens":4,"leak":1}`)},
		)
		for i := 0; i < pbt.IntRange(r, 1, 3); i++ {
			u = append(u, pbt.RawObjectEntry{
				Key: pbt.Pick(r, forbiddenUsageKeys...),
				Raw: pbt.RandomJSONValue(r, 1),
			})
		}
		return []byte(`{"type":"message","id":"msg_1","usage":` + string(pbt.BuildRawJSONObject(u)) + `}`)
	}, nil, func(payload []byte) error {
		out := SanitizeClaudeUsageBytes(payload, nil)
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON: %s", out)
		}
		if err := checkSchemaKeys(gjson.GetBytes(out, "usage"), claudeUsage, "claude_usage"); err != nil {
			return err
		}
		if !bytes.Equal(out, SanitizeClaudeUsageBytes(out, nil)) {
			return fmt.Errorf("SanitizeClaudeUsageBytes not idempotent")
		}
		return nil
	})
}

// ============================================================================
// 2. ID Normalization (commits ba549fdf, 913e6b9c)
// ============================================================================

func TestPBT_NormalizeChatCompletionID(t *testing.T) {
	type idCase struct {
		Object   string
		IDs      []string
		NestedID string
	}
	pbt.ForAll(t, "normalize_chat_completion_id", 400, func(r *rand.Rand) idCase {
		obj := pbt.Pick(r, "chat.completion", "chat.completion.chunk", "chat.completion", "response", "list", "embedding", "")
		n := pbt.IntRange(r, 1, 2)
		ids := make([]string, n)
		for i := 0; i < n; i++ {
			prefix := pbt.Pick(r, "", "resp_", "msg_", "chatcmpl-", "chatcmpl_", "custom-")
			ids[i] = prefix + pbt.UTF8String(r, 0, 12)
		}
		return idCase{
			Object:   obj,
			IDs:      ids,
			NestedID: "call_" + pbt.AlphaNum(r, 4, 8),
		}
	}, nil, func(tc idCase) error {
		var entries []pbt.RawObjectEntry
		objRaw, _ := json.Marshal(tc.Object)
		entries = append(entries, pbt.RawObjectEntry{Key: "object", Raw: objRaw})
		for _, id := range tc.IDs {
			idRaw, _ := json.Marshal(id)
			entries = append(entries, pbt.RawObjectEntry{Key: "id", Raw: idRaw})
		}
		nestedRaw, _ := json.Marshal(tc.NestedID)
		entries = append(entries, pbt.RawObjectEntry{
			Key: "choices",
			Raw: []byte(`[{"index":0,"message":{"tool_calls":[{"id":` + string(nestedRaw) + `}]}}]`),
		})
		payload := pbt.BuildRawJSONObject(entries)
		orig := append([]byte(nil), payload...)

		out := NormalizeChatCompletionID(payload)
		if !bytes.Equal(payload, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON output: %s", out)
		}
		isTarget := tc.Object == "chat.completion" || tc.Object == "chat.completion.chunk"
		if !isTarget {
			if !bytes.Equal(out, orig) {
				return fmt.Errorf("non-target object %q was modified", tc.Object)
			}
			return nil
		}
		// Every top-level string id must start with "chatcmpl-"
		var checkErr error
		gjson.ParseBytes(out).ForEach(func(k, v gjson.Result) bool {
			if k.String() == "id" && v.Type == gjson.String {
				if !strings.HasPrefix(v.String(), "chatcmpl-") {
					checkErr = fmt.Errorf("top-level id %q missing chatcmpl- prefix", v.String())
					return false
				}
			}
			return true
		})
		if checkErr != nil {
			return checkErr
		}
		// Nested tool_call id must be untouched
		if got := gjson.GetBytes(out, "choices.0.message.tool_calls.0.id").String(); got != tc.NestedID {
			return fmt.Errorf("nested id mutated: got %q want %q", got, tc.NestedID)
		}
		// Idempotent
		if out2 := NormalizeChatCompletionID(out); !bytes.Equal(out, out2) {
			return fmt.Errorf("NormalizeChatCompletionID not idempotent:\n1: %s\n2: %s", out, out2)
		}
		return nil
	})
}

func TestPBT_NormalizeClaudeMessageID(t *testing.T) {
	type claudeIDCase struct {
		Type     string
		ID       string
		NestedID string
	}
	pbt.ForAll(t, "normalize_claude_message_id", 400, func(r *rand.Rand) claudeIDCase {
		kind := pbt.Pick(r, "message", "message_start", "content_block_delta", "message_delta", "ping", "error")
		prefix := pbt.Pick(r, "", "resp_", "chatcmpl-", "chatcmpl_", "msg-", "msg_", "agy_")
		body := pbt.UTF8String(r, 0, 10)
		return claudeIDCase{
			Type:     kind,
			ID:       prefix + body,
			NestedID: "toolu_" + pbt.AlphaNum(r, 4, 8),
		}
	}, nil, func(tc claudeIDCase) error {
		idRaw, _ := json.Marshal(tc.ID)
		nestedRaw, _ := json.Marshal(tc.NestedID)
		var payload []byte
		if tc.Type == "message_start" {
			payload = []byte(fmt.Sprintf(`{"type":"message_start","message":{"id":%s,"type":"message","content":[{"type":"tool_use","id":%s}]}}`, idRaw, nestedRaw))
		} else {
			payload = []byte(fmt.Sprintf(`{"type":%q,"id":%s,"content":[{"type":"tool_use","id":%s}]}`, tc.Type, idRaw, nestedRaw))
		}
		orig := append([]byte(nil), payload...)
		out := NormalizeClaudeMessageID(payload)
		if !bytes.Equal(payload, orig) {
			return fmt.Errorf("input mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON output: %s", out)
		}
		if tc.Type != "message" && tc.Type != "message_start" {
			if !bytes.Equal(out, orig) {
				return fmt.Errorf("non-target type %q modified", tc.Type)
			}
			return nil
		}
		idPath := "id"
		nestedPath := "content.0.id"
		if tc.Type == "message_start" {
			idPath = "message.id"
			nestedPath = "message.content.0.id"
		}
		gotID := gjson.GetBytes(out, idPath).String()
		if tc.ID == "" {
			if gotID != "" {
				return fmt.Errorf("empty id mutated to %q", gotID)
			}
		} else if !strings.HasPrefix(gotID, "msg_") {
			return fmt.Errorf("normalized Claude id %q missing msg_ prefix (input %q)", gotID, tc.ID)
		}
		if gotNested := gjson.GetBytes(out, nestedPath).String(); gotNested != tc.NestedID {
			return fmt.Errorf("nested tool_use id mutated: %q != %q", gotNested, tc.NestedID)
		}
		// Idempotent
		if out2 := NormalizeClaudeMessageID(out); !bytes.Equal(out, out2) {
			return fmt.Errorf("NormalizeClaudeMessageID not idempotent")
		}
		return nil
	})
}

// ============================================================================
// 3. prompt_tokens_details.cached_tokens Always Present (commit 3c807d6d)
// ============================================================================

func TestPBT_EnsureChatCachedTokensAlwaysPresent(t *testing.T) {
	pbt.ForAll(t, "chat_cached_tokens_always_present", 400, func(r *rand.Rand) []byte {
		obj := pbt.Pick(r, "chat.completion", "chat.completion.chunk")
		usageKind := r.IntN(6)
		var usageRaw string
		switch usageKind {
		case 0:
			usageRaw = `{}`
		case 1:
			usageRaw = fmt.Sprintf(`{"prompt_tokens":%d,"completion_tokens":%d}`, pbt.IntRange(r, 0, 1000), pbt.IntRange(r, 0, 1000))
		case 2:
			usageRaw = `{"prompt_tokens":10,"prompt_tokens_details":null}`
		case 3:
			usageRaw = `{"prompt_tokens":10,"prompt_tokens_details":{}}`
		case 4:
			usageRaw = `{"prompt_tokens":10,"prompt_tokens_details":{"audio_tokens":3}}`
		default:
			usageRaw = fmt.Sprintf(`{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":%d,"text_tokens":5}}`, pbt.IntRange(r, 0, 100))
		}
		var entries []pbt.RawObjectEntry
		entries = append(entries,
			pbt.RawObjectEntry{Key: "id", Raw: []byte(`"resp_` + pbt.AlphaNum(r, 3, 8) + `"`)},
			pbt.RawObjectEntry{Key: "object", Raw: []byte(`"` + obj + `"`)},
			pbt.RawObjectEntry{Key: "usage", Raw: []byte(usageRaw)},
		)
		if pbt.Bool(r) {
			// Duplicate usage object without details
			entries = append(entries, pbt.RawObjectEntry{Key: "usage", Raw: []byte(`{"prompt_tokens":5}`)})
		}
		return pbt.BuildRawJSONObject(entries)
	}, nil, func(payload []byte) error {
		orig := append([]byte(nil), payload...)
		existingCached := gjson.GetBytes(orig, "usage.prompt_tokens_details.cached_tokens")

		out := NormalizeChatCompletion(payload)
		if !bytes.Equal(payload, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON output: %s", out)
		}
		// Every usage object must have prompt_tokens_details.cached_tokens
		var checkErr error
		gjson.ParseBytes(out).ForEach(func(k, v gjson.Result) bool {
			if k.String() == "usage" && v.IsObject() {
				ct := v.Get("prompt_tokens_details.cached_tokens")
				if !ct.Exists() {
					checkErr = fmt.Errorf("missing prompt_tokens_details.cached_tokens in %s", v.Raw)
					return false
				}
			}
			return true
		})
		if checkErr != nil {
			return checkErr
		}
		// Existing cached_tokens value must not be altered
		if existingCached.Exists() {
			got := gjson.GetBytes(out, "usage.prompt_tokens_details.cached_tokens")
			if got.Raw != existingCached.Raw {
				return fmt.Errorf("existing cached_tokens mutated: got %s want %s", got.Raw, existingCached.Raw)
			}
		}
		// Idempotent
		if out2 := NormalizeChatCompletion(out); !bytes.Equal(out, out2) {
			return fmt.Errorf("NormalizeChatCompletion not idempotent:\n1: %s\n2: %s", out, out2)
		}
		return nil
	})
}

// ============================================================================
// 4. Stream Scanner Exact Bare [DONE] Marker (commit 5877aa73)
// ============================================================================

func TestPBT_StreamScannerExactDoneMarker(t *testing.T) {
	pbt.ForAll(t, "stream_scanner_exact_done_marker", 100, func(r *rand.Rand) []string {
		n := pbt.IntRange(r, 1, 6)
		payloads := make([]string, n)
		for i := 0; i < n; i++ {
			// Intentionally include "[DONE]" inside JSON strings and suffixes
			text := pbt.Pick(r, "[DONE]", "prefix [DONE] suffix", `{"delta":"[DONE]"}`, pbt.AlphaNum(r, 1, 10))
			raw, _ := json.Marshal(text)
			payloads[i] = `{"content":` + string(raw) + `}`
		}
		return payloads
	}, nil, func(payloads []string) error {
		var stream strings.Builder
		for _, p := range payloads {
			stream.WriteString("data: " + p + "\n\n")
		}
		// Non-exact DONE suffix must NOT terminate before real [DONE], wait:
		// a line "data: [DONE] trailing" is not bare "[DONE]" and must be passed to handler.
		stream.WriteString("data: [DONE]\n\n")
		stream.WriteString("data: {\"after_done\":true}\n\n")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		resp := &http.Response{Body: io.NopCloser(strings.NewReader(stream.String()))}
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, DisablePing: true}

		var got []string
		StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
			got = append(got, data)
		})
		if len(got) != len(payloads) {
			return fmt.Errorf("received %d frames, want %d (got=%v)", len(got), len(payloads), got)
		}
		for i := range payloads {
			if got[i] != payloads[i] {
				return fmt.Errorf("frame %d mismatch: got %q want %q", i, got[i], payloads[i])
			}
		}
		if info.StreamStatus.EndReason != relaycommon.StreamEndReasonDone {
			return fmt.Errorf("EndReason = %v, want Done", info.StreamStatus.EndReason)
		}
		return nil
	})
}

func FuzzNormalizeChatCompletion(f *testing.F) {
	f.Add([]byte(`{"id":"resp_123","object":"chat.completion","usage":{"prompt_tokens":5}}`))
	f.Add([]byte(`{"id":"msg_abc","object":"chat.completion.chunk","usage":{"prompt_tokens_details":null}}`))
	f.Add([]byte(`{"id":"resp_123","object":"response","usage":{}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		orig := append([]byte(nil), data...)
		out := NormalizeChatCompletion(data)
		if !bytes.Equal(data, orig) {
			t.Fatal("input mutated")
		}
		if !bytes.Equal(out, NormalizeChatCompletion(out)) {
			t.Fatalf("not idempotent: %s", out)
		}
	})
}

func FuzzNormalizeClaudeMessageID(f *testing.F) {
	f.Add([]byte(`{"type":"message","id":"resp_123"}`))
	f.Add([]byte(`{"type":"message_start","message":{"id":"chatcmpl-xyz"}}`))
	f.Add([]byte(`{"type":"message","id":""}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		orig := append([]byte(nil), data...)
		out := NormalizeClaudeMessageID(data)
		if !bytes.Equal(data, orig) {
			t.Fatal("input mutated")
		}
		if !bytes.Equal(out, NormalizeClaudeMessageID(out)) {
			t.Fatalf("not idempotent: %s", out)
		}
	})
}
