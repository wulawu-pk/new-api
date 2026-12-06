package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/pbt"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/tidwall/gjson"
)

// ============================================================================
// 1. Claude Native Messages Public Schema Projection
//    (commits b2b9e7fb, 06cf7612, 23956326, dce35b6d, bbedf050)
// ============================================================================

func genDirtyClaudeMessage(r *rand.Rand) []byte {
	var blocks []string
	for i := 0; i < pbt.IntRange(r, 0, 5); i++ {
		switch r.IntN(5) {
		case 0:
			txt, _ := json.Marshal(pbt.UTF8String(r, 0, 12))
			blocks = append(blocks, fmt.Sprintf(`{"type":"text","text":%s,"xpv_secret":1}`, txt))
		case 1:
			blocks = append(blocks, `{"type":"thinking","thinking":"hmm","signature":"sig123","upstream_hint":"bad"}`)
		case 2:
			blocks = append(blocks, `{"type":"tool_use","id":"toolu_1","name":"run","input":{"k":12345678901234567},"caller":{"type":"direct","secret_caller":1},"unknown_tool_field":true}`)
		case 3:
			blocks = append(blocks, `{"type":"upstream_private_block","secret":"must_drop"}`)
		default:
			blocks = append(blocks, `{"no_type_field":true,"secret":"must_drop"}`)
		}
	}
	var entries []pbt.RawObjectEntry
	entries = append(entries,
		pbt.RawObjectEntry{Key: "id", Raw: []byte(`"msg_` + pbt.AlphaNum(r, 4, 10) + `"`)},
		pbt.RawObjectEntry{Key: "type", Raw: []byte(`"message"`)},
		pbt.RawObjectEntry{Key: "role", Raw: []byte(`"assistant"`)},
		pbt.RawObjectEntry{Key: "model", Raw: []byte(`"claude-opus-5-5"`)},
		pbt.RawObjectEntry{Key: "content", Raw: []byte("[" + strings.Join(blocks, ",") + "]")},
		pbt.RawObjectEntry{Key: "stop_reason", Raw: []byte(`"end_turn"`)},
		pbt.RawObjectEntry{Key: "usage", Raw: []byte(`{"input_tokens":100,"output_tokens":20,"iterations":[{"input_tokens":100}],"billing_usage":{"cost":1},"provider_usage":{"credits":0.5}}`)},
		pbt.RawObjectEntry{Key: "provider_usage", Raw: []byte(`{"provider":"kiro","credits":0.042}`)},
		pbt.RawObjectEntry{Key: "input_transformations", Raw: []byte(`[{"type":"thinking_dropped","path":"messages.0","reason":"sig","secret":1},{"type":"unknown_transform","x":1}]`)},
	)
	for i := 0; i < pbt.IntRange(r, 1, 4); i++ {
		entries = append(entries, pbt.RawObjectEntry{
			Key: pbt.Pick(r, "xpv_flag", "context_management", "upstream_id", "rate_limits", "billing_usage"),
			Raw: pbt.RandomJSONValue(r, 1),
		})
	}
	return pbt.BuildRawJSONObject(entries)
}

func TestPBT_ProjectClaudeMessageSchemaAndBetaGating(t *testing.T) {
	pbt.ForAll(t, "claude_message_public_projection", 300, func(r *rand.Rand) struct {
		Body            []byte
		ThinkingBinding bool
	} {
		return struct {
			Body            []byte
			ThinkingBinding bool
		}{Body: genDirtyClaudeMessage(r), ThinkingBinding: pbt.Bool(r)}
	}, nil, func(tc struct {
		Body            []byte
		ThinkingBinding bool
	}) error {
		orig := append([]byte(nil), tc.Body...)
		opts := ClaudeProjectOptions{ThinkingBinding: tc.ThinkingBinding}
		out := ProjectClaudeMessageFor(tc.Body, opts, relaycommon.NewResponsesSanitizeAudit())
		if !bytes.Equal(tc.Body, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("output invalid JSON: %s", out)
		}
		parsed := gjson.ParseBytes(out)
		var checkErr error
		parsed.ForEach(func(k, _ gjson.Result) bool {
			key := k.String()
			if key == "input_transformations" {
				if !tc.ThinkingBinding {
					checkErr = fmt.Errorf("input_transformations leaked without beta header")
					return false
				}
				return true
			}
			if !slices.Contains(claudePublicMessageFields, key) {
				checkErr = fmt.Errorf("disallowed top-level key %q survived", key)
				return false
			}
			return true
		})
		if checkErr != nil {
			return checkErr
		}
		if parsed.Get("usage.iterations").Exists() || parsed.Get("usage.billing_usage").Exists() || parsed.Get("usage.provider_usage").Exists() {
			return fmt.Errorf("private usage fields survived: %s", parsed.Get("usage").Raw)
		}
		for _, blk := range parsed.Get("content").Array() {
			bType := blk.Get("type").String()
			allowed, ok := claudePublicBlockFields[bType]
			if !ok {
				return fmt.Errorf("unknown block type %q survived", bType)
			}
			blk.ForEach(func(k, _ gjson.Result) bool {
				if !slices.Contains(allowed, k.String()) {
					checkErr = fmt.Errorf("block %s leaked key %q", bType, k.String())
					return false
				}
				return true
			})
			if checkErr != nil {
				return checkErr
			}
		}
		// Idempotency
		out2 := ProjectClaudeMessageFor(out, opts, nil)
		if !bytes.Equal(out, out2) {
			return fmt.Errorf("ProjectClaudeMessageFor not idempotent")
		}
		return nil
	})
}

func TestPBT_ClaudeProjectOptionsFromBetas(t *testing.T) {
	pbt.ForAll(t, "claude_beta_header_parsing", 250, func(r *rand.Rand) struct {
		Headers []string
		HasBeta bool
	} {
		has := pbt.Bool(r)
		lines := make([]string, pbt.IntRange(r, 0, 3))
		for i := range lines {
			toks := []string{pbt.Pick(r, "prompt-caching-2024-07-31", "interleaved-thinking-2025-05-14", "other-beta")}
			if has && i == len(lines)-1 {
				toks = append(toks, " "+claudeThinkingBindingBeta+" ")
			}
			lines[i] = strings.Join(toks, ",")
		}
		if len(lines) == 0 && has {
			lines = []string{claudeThinkingBindingBeta}
		}
		return struct {
			Headers []string
			HasBeta bool
		}{Headers: lines, HasBeta: has}
	}, nil, func(tc struct {
		Headers []string
		HasBeta bool
	}) error {
		got := ClaudeProjectOptionsFromBetas(tc.Headers)
		if got.ThinkingBinding != tc.HasBeta {
			return fmt.Errorf("headers=%v: got ThinkingBinding=%v want %v", tc.Headers, got.ThinkingBinding, tc.HasBeta)
		}
		return nil
	})
}

func TestPBT_ProjectClaudeStreamPlanIndexContiguityAndIsolation(t *testing.T) {
	// Random stream of mixed valid & private blocks: emitted start indices must
	// be strictly contiguous 0,1,2... and deltas for suppressed blocks must never
	// be forwarded.
	pbt.ForAll(t, "claude_stream_plan_invariants", 250, func(r *rand.Rand) []string {
		var frames []string
		frames = append(frames, `{"type":"message_start","message":{"id":"msg_1","type":"message","content":[],"usage":{"input_tokens":5,"output_tokens":0,"iterations":[]},"provider_usage":{"credits":0}}}`)
		numBlocks := pbt.IntRange(r, 1, 6)
		for idx := 0; idx < numBlocks; idx++ {
			isPrivate := pbt.Bool(r)
			if isPrivate {
				frames = append(frames, fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"private_upstream_block","secret":1}}`, idx))
				frames = append(frames, fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":"secret_delta"}}`, idx))
				frames = append(frames, fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, idx))
			} else {
				frames = append(frames, fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":"","extra":1}}`, idx))
				// Valid delta + mismatched delta type
				frames = append(frames, fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":"ok","leak":2}}`, idx))
				frames = append(frames, fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"thinking_delta","thinking":"wrong_kind"}}`, idx))
				frames = append(frames, fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, idx))
			}
			// Inject an unknown event frame
			if pbt.Bool(r) {
				frames = append(frames, `{"type":"upstream_heartbeat","secret":true}`)
			}
		}
		frames = append(frames, `{"type":"message_delta","delta":{"stop_reason":"end_turn","secret":1},"usage":{"output_tokens":10,"iterations":[]},"provider_usage":{"credits":0.1}}`)
		frames = append(frames, `{"type":"message_stop"}`)
		return frames
	}, nil, func(frames []string) error {
		plan := NewClaudeStreamPlan()
		audit := relaycommon.NewResponsesSanitizeAudit()
		expectedNextIndex := int64(0)
		for _, frame := range frames {
			out, keep := ProjectClaudeStreamFrame([]byte(frame), ClaudeProjectOptions{}, audit, plan)
			if !keep {
				continue
			}
			if !gjson.ValidBytes(out) {
				return fmt.Errorf("invalid emitted frame JSON: %s", out)
			}
			if strings.Contains(string(out), "secret_delta") || strings.Contains(string(out), "wrong_kind") || strings.Contains(string(out), "provider_usage") {
				return fmt.Errorf("suppressed/private content leaked: %s", out)
			}
			if gjson.GetBytes(out, "type").String() == "content_block_start" {
				gotIdx := gjson.GetBytes(out, "index").Int()
				if gotIdx != expectedNextIndex {
					return fmt.Errorf("non-contiguous emitted index: got %d want %d", gotIdx, expectedNextIndex)
				}
				expectedNextIndex++
			}
		}
		return nil
	})
}

// ============================================================================
// 2. Kiro provider_usage.credits Bounds & Stripping (commits 0f4ced52, 5c37a436)
// ============================================================================

func TestPBT_CaptureClaudeProviderUsageBounds(t *testing.T) {
	// Invalid credits (negative, > maxProviderCredits, non-finite, non-number) MUST be rejected.
	pbt.ForAll(t, "kiro_credits_reject_invalid", 300, func(r *rand.Rand) string {
		switch r.IntN(6) {
		case 0:
			return fmt.Sprintf(`{"provider_usage":{"provider":"kiro","credits":%f}}`, -0.0001-r.Float64()*1000)
		case 1:
			return fmt.Sprintf(`{"provider_usage":{"provider":"kiro","credits":%f}}`, maxProviderCredits+0.0001+r.Float64()*100000)
		case 2:
			return `{"provider_usage":{"provider":"kiro","credits":1e999}}`
		case 3:
			return `{"provider_usage":{"provider":"kiro","credits":-1e999}}`
		case 4:
			return `{"provider_usage":{"provider":"kiro","credits":"0.5"}}`
		default:
			return `{"provider_usage":{"provider":"kiro","credits":null}}`
		}
	}, nil, func(raw string) error {
		info := &relaycommon.RelayInfo{}
		captureClaudeProviderUsage(info, []byte(raw))
		if info.ProviderUsage != nil {
			return fmt.Errorf("invalid credits accepted: input=%s captured=%#v", raw, info.ProviderUsage)
		}
		return nil
	})

	// Valid finite credits in [0, maxProviderCredits] MUST be captured accurately.
	pbt.ForAll(t, "kiro_credits_accept_valid", 300, func(r *rand.Rand) float64 {
		if r.IntN(20) == 0 {
			return 0
		}
		if r.IntN(20) == 1 {
			return maxProviderCredits
		}
		return r.Float64() * maxProviderCredits
	}, nil, func(credits float64) error {
		raw := fmt.Sprintf(`{"provider_usage":{"provider":"kiro","credits":%.6f,"context_usage_percentage":1e999}}`, credits)
		info := &relaycommon.RelayInfo{}
		captureClaudeProviderUsage(info, []byte(raw))
		if info.ProviderUsage == nil {
			return fmt.Errorf("valid credits %.6f rejected", credits)
		}
		got, ok := info.ProviderUsage["credits"].(float64)
		if !ok || math.Abs(got-credits) > 1e-5 {
			return fmt.Errorf("captured credits=%v want %.6f", info.ProviderUsage["credits"], credits)
		}
		if _, hasPct := info.ProviderUsage["context_usage_percentage"]; hasPct {
			return fmt.Errorf("non-finite context_usage_percentage should be dropped")
		}
		return nil
	})

	// stripClaudeProviderUsage removes top-level and message.provider_usage but preserves text mentions.
	pbt.ForAll(t, "strip_claude_provider_usage", 200, func(r *rand.Rand) string {
		return pbt.UTF8String(r, 0, 20) + " provider_usage " + pbt.UTF8String(r, 0, 10)
	}, nil, func(text string) error {
		textRaw, _ := json.Marshal(text)
		raw := []byte(fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_1","content":[{"type":"text","text":%s}],"provider_usage":{"credits":1}},"provider_usage":{"credits":2}}`, textRaw))
		stripped := stripClaudeProviderUsage(raw)
		if !gjson.ValidBytes(stripped) {
			return fmt.Errorf("invalid JSON: %s", stripped)
		}
		if gjson.GetBytes(stripped, "provider_usage").Exists() || gjson.GetBytes(stripped, "message.provider_usage").Exists() {
			return fmt.Errorf("provider_usage survived: %s", stripped)
		}
		if got := gjson.GetBytes(stripped, "message.content.0.text").String(); got != text {
			return fmt.Errorf("text content altered: got %q want %q", got, text)
		}
		return nil
	})
}

func FuzzProjectClaudeMessage(f *testing.F) {
	f.Add([]byte(upstreamPrivateMessage))
	f.Add([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"busy","secret":1},"provider_usage":{"credits":1}}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, data []byte) {
		orig := append([]byte(nil), data...)
		out := ProjectClaudeMessage(data, relaycommon.NewResponsesSanitizeAudit())
		if !bytes.Equal(data, orig) {
			t.Fatal("input mutated")
		}
		if gjson.ValidBytes(data) && gjson.ParseBytes(data).IsObject() {
			if !gjson.ValidBytes(out) {
				t.Fatalf("invalid output JSON: %s", out)
			}
			if gjson.GetBytes(out, "provider_usage").Exists() {
				t.Fatalf("provider_usage leaked: %s", out)
			}
		}
	})
}
