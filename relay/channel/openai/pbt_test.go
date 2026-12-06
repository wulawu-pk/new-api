package openai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/pkg/pbt"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// ============================================================================
// 1. Stream vs Non-Stream Stop Sequence Truncation (commit dee9e144)
// ============================================================================

type stopCase struct {
	Content string
	Stops   []string
	Chunks  []string
}

func genStopCaseMultiByte(r *rand.Rand) stopCase {
	// Generate 1..4 stop sequences with byte length >= 2 (single-byte stops
	// trigger a real index-out-of-range panic in chat_stop.go:74, which is
	// explicitly captured in TestPBT_ChatStopSingleByteStopPanic_KnownBug).
	numStops := pbt.IntRange(r, 1, 4)
	stops := make([]string, 0, numStops)
	for i := 0; i < numStops; i++ {
		if pbt.Bool(r) {
			stops = append(stops, pbt.Pick(r, "END", "STOP", "\n\n", "###", "停止", "🚀END", "</end>", "ab"))
		} else {
			s := pbt.UTF8String(r, 2, 6)
			for len(s) < 2 {
				s += "X"
			}
			stops = append(stops, s)
		}
	}
	// Build content that sometimes embeds stop sequences (including overlapping /
	// repeated / at boundaries) and sometimes does not.
	var sb strings.Builder
	parts := pbt.IntRange(r, 0, 8)
	for i := 0; i < parts; i++ {
		if r.IntN(4) == 0 {
			sb.WriteString(stops[r.IntN(len(stops))])
		} else {
			sb.WriteString(pbt.UTF8String(r, 0, 10))
		}
	}
	content := sb.String()
	chunks := pbt.SplitUTF8(r, content, 12)
	return stopCase{Content: content, Stops: stops, Chunks: chunks}
}

func shrinkStopCase(tc stopCase) []stopCase {
	var out []stopCase
	if len(tc.Stops) > 1 {
		for i := range tc.Stops {
			s := append([]string(nil), tc.Stops[:i]...)
			s = append(s, tc.Stops[i+1:]...)
			out = append(out, stopCase{Content: tc.Content, Stops: s, Chunks: tc.Chunks})
		}
	}
	if len(tc.Chunks) > 1 {
		// Merge adjacent chunks
		for i := 0; i < len(tc.Chunks)-1; i++ {
			c := make([]string, 0, len(tc.Chunks)-1)
			c = append(c, tc.Chunks[:i]...)
			c = append(c, tc.Chunks[i]+tc.Chunks[i+1])
			c = append(c, tc.Chunks[i+2:]...)
			out = append(out, stopCase{Content: tc.Content, Stops: tc.Stops, Chunks: c})
		}
		// Drop last chunk
		c := append([]string(nil), tc.Chunks[:len(tc.Chunks)-1]...)
		out = append(out, stopCase{Content: strings.Join(c, ""), Stops: tc.Stops, Chunks: c})
	}
	return out
}

func runStreamStop(stops []string, chunks []string) (assembled string, hit bool, finishReason string, err error) {
	f := newChatStopFilter(stopTestInfo(stops))
	var sb strings.Builder
	for _, ch := range chunks {
		raw, _ := json.Marshal(ch)
		frame := `{"choices":[{"index":0,"delta":{"content":` + string(raw) + `}}]}`
		out := f.FilterChunk(frame)
		if !gjson.Valid(out) {
			return "", false, "", fmt.Errorf("FilterChunk produced invalid JSON: %s", out)
		}
		delta := gjson.Get(out, "choices.0.delta.content")
		if delta.Exists() && delta.Type == gjson.String {
			if !utf8.ValidString(delta.String()) {
				return "", false, "", fmt.Errorf("FilterChunk split UTF-8 rune: %q", delta.String())
			}
			sb.WriteString(delta.String())
		}
	}
	finalFrame := `{"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`
	if f.hit {
		finalFrame = f.FilterChunk(finalFrame)
	} else {
		finalFrame = f.InjectTail(finalFrame)
		if tail := gjson.Get(finalFrame, "choices.0.delta.content"); tail.Exists() && tail.Type == gjson.String {
			if !utf8.ValidString(tail.String()) {
				return "", false, "", fmt.Errorf("InjectTail produced invalid UTF-8: %q", tail.String())
			}
			sb.WriteString(tail.String())
		}
	}
	return sb.String(), f.hit, gjson.Get(finalFrame, "choices.0.finish_reason").String(), nil
}

func TestPBT_ChatStopStreamEquivalence(t *testing.T) {
	pbt.ForAll(t, "chat_stop_stream_vs_nonstream", 500, genStopCaseMultiByte, shrinkStopCase, func(tc stopCase) error {
		// Non-stream reference via full JSON body
		rawContent, _ := json.Marshal(tc.Content)
		body := []byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":` + string(rawContent) + `},"finish_reason":"length"}]}`)
		bodyCopy := append([]byte(nil), body...)
		trimmedBody := trimChatCompletionsBody(body, tc.Stops)
		if !bytes.Equal(body, bodyCopy) {
			return fmt.Errorf("trimChatCompletionsBody mutated input slice")
		}
		if !gjson.ValidBytes(trimmedBody) {
			return fmt.Errorf("trimChatCompletionsBody returned invalid JSON: %s", trimmedBody)
		}
		nonStreamContent := gjson.GetBytes(trimmedBody, "choices.0.message.content").String()
		nonStreamFR := gjson.GetBytes(trimmedBody, "choices.0.finish_reason").String()
		_, expectedHit := trimChatStopContent(tc.Content, tc.Stops)

		streamContent, streamHit, streamFR, err := runStreamStop(tc.Stops, tc.Chunks)
		if err != nil {
			return err
		}

		// Core streaming equivalence invariant: chunking never changes output.
		if streamContent != nonStreamContent {
			return fmt.Errorf("stream (%q) != non-stream (%q) for content=%q stops=%q chunks=%q",
				streamContent, nonStreamContent, tc.Content, tc.Stops, tc.Chunks)
		}
		if streamHit != expectedHit {
			return fmt.Errorf("streamHit=%v != expectedHit=%v", streamHit, expectedHit)
		}
		// Output must never contain any stop sequence.
		for _, s := range tc.Stops {
			if strings.Contains(streamContent, s) {
				return fmt.Errorf("output %q still contains stop %q", streamContent, s)
			}
		}
		// Output must always be valid UTF-8 and a prefix of original content.
		if !utf8.ValidString(streamContent) {
			return fmt.Errorf("output is not valid UTF-8: %q", streamContent)
		}
		if !strings.HasPrefix(tc.Content, streamContent) {
			return fmt.Errorf("output %q is not a prefix of input %q", streamContent, tc.Content)
		}
		// No hit => lossless & original bytes untouched on non-stream.
		if !expectedHit {
			if streamContent != tc.Content {
				return fmt.Errorf("no-hit lost data: got %q want %q", streamContent, tc.Content)
			}
			if !bytes.Equal(trimmedBody, body) {
				return fmt.Errorf("no-hit non-stream modified body")
			}
		} else {
			// On hit, finish_reason "length" must become "stop".
			if nonStreamFR != "stop" || streamFR != "stop" {
				return fmt.Errorf("on hit finish_reason nonStream=%q stream=%q, want stop", nonStreamFR, streamFR)
			}
		}
		return nil
	})
}

func TestPBT_ChatStopToolCallsUntouched(t *testing.T) {
	pbt.ForAll(t, "chat_stop_tool_calls_preserved", 200, func(r *rand.Rand) []string {
		return []string{pbt.Pick(r, "END", "STOP", "call_", "lookup", "arg")}
	}, nil, func(stops []string) error {
		toolBody := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_END","type":"function","function":{"name":"lookup","arguments":"{\"x\":\"END\"}"}}]},"finish_reason":"tool_calls"}]}`)
		out := trimChatCompletionsBody(toolBody, stops)
		if !bytes.Equal(out, toolBody) {
			return fmt.Errorf("tool_calls body modified: %s", out)
		}
		f := newChatStopFilter(stopTestInfo(stops))
		chunk := `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_END","function":{"arguments":"END"}}]}}],"finish_reason":null}`
		if got := f.FilterChunk(chunk); got != chunk {
			return fmt.Errorf("stream tool_calls chunk modified: %s", got)
		}
		return nil
	})
}

func TestPBT_ChatStopMalformedJSONSafe(t *testing.T) {
	pbt.ForAll(t, "chat_stop_malformed_json", 200, func(r *rand.Rand) string {
		return pbt.UTF8String(r, 0, 40)
	}, pbt.ShrinkString, func(raw string) error {
		if gjson.Valid(raw) {
			return nil
		}
		f := newChatStopFilter(stopTestInfo([]string{"END"}))
		if got := f.FilterChunk(raw); got != raw {
			return fmt.Errorf("FilterChunk altered invalid JSON: %q -> %q", raw, got)
		}
		if got := string(trimChatCompletionsBody([]byte(raw), []string{"END"})); got != raw {
			return fmt.Errorf("trimChatCompletionsBody altered invalid JSON: %q -> %q", raw, got)
		}
		return nil
	})
}

// TestPBT_ChatStopSingleByteStopPanic_KnownBug documents a genuine production
// defect discovered by TestPBT_ChatStopStreamEquivalence:
// When all client stop sequences have byte length 1 (e.g. "\n", ".", "a"),
// newChatStopFilter sets f.hold = 0. Then feed() computes
// keep = len(pending) - f.hold == len(pending) and evaluates
// utf8.RuneStart(pending[keep]) at chat_stop.go:74 -> runtime index out of range panic!
func TestPBT_ChatStopSingleByteStopPanic_KnownBug(t *testing.T) {
	panicked := 0
	total := 0
	for _, stop := range []string{"\n", ".", ",", ";", "!", "a", "Z", "0"} {
		for _, chunk := range []string{"hello", "中文", "🚀", "x"} {
			if strings.Contains(chunk, stop) {
				continue
			}
			total++
			func() {
				defer func() {
					if r := recover(); r != nil {
						panicked++
					}
				}()
				f := newChatStopFilter(stopTestInfo([]string{stop}))
				raw, _ := json.Marshal(chunk)
				_ = f.FilterChunk(`{"choices":[{"index":0,"delta":{"content":` + string(raw) + `}}]}`)
			}()
		}
	}
	if panicked != total {
		t.Fatalf("expected known bug panic on %d/%d single-byte stop cases, got %d (if fixed, merge single-byte stops back into TestPBT_ChatStopStreamEquivalence!)", total, total, panicked)
	}
	t.Logf("CONFIRMED REAL BUG (chat_stop.go:74): %d/%d single-byte stop sequence cases panicked with index out of range when f.hold == 0", panicked, total)
}

// FuzzChatStopStreamEquivalence is a native Go fuzz target for stop truncation.
func FuzzChatStopStreamEquivalence(f *testing.F) {
	f.Add("hello END world", "END", uint8(3))
	f.Add("中文停止测试继续", "停止", uint8(2))
	f.Add("🚀🔥🎯END", "🎯E", uint8(1))
	f.Add("no match here", "ZZZ", uint8(4))
	f.Fuzz(func(t *testing.T, content, stop string, splitStep uint8) {
		if !utf8.ValidString(content) || !utf8.ValidString(stop) || len(stop) < 2 {
			return
		}
		step := int(splitStep%7) + 1
		runes := []rune(content)
		var chunks []string
		for i := 0; i < len(runes); i += step {
			end := min(i+step, len(runes))
			chunks = append(chunks, string(runes[i:end]))
		}
		if len(chunks) == 0 {
			chunks = []string{""}
		}
		want, wantHit := trimChatStopContent(content, []string{stop})
		got, gotHit, _, err := runStreamStop([]string{stop}, chunks)
		if err != nil {
			t.Fatal(err)
		}
		if got != want || gotHit != wantHit {
			t.Fatalf("mismatch content=%q stop=%q chunks=%q: got (%q,%v) want (%q,%v)",
				content, stop, chunks, got, gotHit, want, wantHit)
		}
	})
}

// ============================================================================
// 2. Responses / Compaction / Event Public Schema Projection
//    (commits e8e49fa8, 97113bef, a49cd1b6, 8e1224ae, 49099b01, 85feb669, e71b3b74)
// ============================================================================

var privateNoiseKeys = []string{
	"provider_usage", "billing_usage", "rate_limits", "upstream_id",
	"turn_token", "channel_id", "x_internal_cost", "prompt_cache_secret",
	"codex_internal", "debug_trace",
}

func genResponsesPayload(r *rand.Rand, compact bool) []byte {
	var entries []pbt.RawObjectEntry
	entries = append(entries,
		pbt.RawObjectEntry{Key: "id", Raw: []byte(`"resp_` + pbt.AlphaNum(r, 4, 12) + `"`)},
		pbt.RawObjectEntry{Key: "object", Raw: []byte(`"response"`)},
		pbt.RawObjectEntry{Key: "created_at", Raw: []byte(fmt.Sprintf("%d", pbt.Int64Range(r, 1700000000, 1800000000)))},
	)
	if !compact {
		entries = append(entries,
			pbt.RawObjectEntry{Key: "status", Raw: []byte(`"completed"`)},
			pbt.RawObjectEntry{Key: "model", Raw: []byte(`"gpt-6.2-astra"`)},
		)
	}
	// Build usage with allowed + disallowed + duplicate keys
	var usageEntries []pbt.RawObjectEntry
	usageEntries = append(usageEntries,
		pbt.RawObjectEntry{Key: "input_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 50000)))},
		pbt.RawObjectEntry{Key: "output_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 50000)))},
		pbt.RawObjectEntry{Key: "total_tokens", Raw: []byte(fmt.Sprintf("%d", pbt.IntRange(r, 0, 100000)))},
		pbt.RawObjectEntry{Key: "input_tokens_details", Raw: []byte(`{"cached_tokens":12,"cache_write_tokens":99,"cache_creation_input_tokens":7,"secret":true}`)},
		pbt.RawObjectEntry{Key: "output_tokens_details", Raw: []byte(`{"reasoning_tokens":5,"internal_detail":42}`)},
	)
	for i := 0; i < pbt.IntRange(r, 1, 3); i++ {
		usageEntries = append(usageEntries, pbt.RawObjectEntry{
			Key: pbt.Pick(r, privateNoiseKeys...),
			Raw: pbt.RandomJSONValue(r, 1),
		})
	}
	entries = append(entries, pbt.RawObjectEntry{Key: "usage", Raw: pbt.BuildRawJSONObject(usageEntries)})
	// Occasionally add a duplicate usage key with private fields
	if pbt.Bool(r) {
		entries = append(entries, pbt.RawObjectEntry{
			Key: "usage",
			Raw: []byte(`{"input_tokens":999,"billing_usage":{"cost":99},"rate_limits":{"rpm":1}}`),
		})
	}
	// Output items: mix valid message/reasoning/function_call with unknown item types & extra fields
	var items [][]byte
	for i := 0; i < pbt.IntRange(r, 0, 4); i++ {
		switch r.IntN(4) {
		case 0:
			items = append(items, []byte(`{"id":"msg_1","type":"message","status":"completed","role":"assistant","secret_item":1,"content":[{"type":"output_text","text":"hi","secret_part":2},{"type":"upstream_private_part","x":1}]}`))
		case 1:
			items = append(items, []byte(`{"id":"fc_1","type":"function_call","call_id":"c1","name":"fn","arguments":"{}","upstream_meta":true}`))
		case 2:
			items = append(items, []byte(`{"id":"bad_1","type":"upstream_secret_item","secret":"leak"}`))
		default:
			items = append(items, []byte(`{"id":"r_1","type":"reasoning","summary":[{"type":"summary_text","text":"think","leak":1}],"encrypted_content":"abc","extra":9}`))
		}
	}
	entries = append(entries, pbt.RawObjectEntry{Key: "output", Raw: []byte("[" + strings.Join(bytesToStrings(items), ",") + "]")})
	// Inject 1..5 random private top-level keys (including rate_limits & provider_usage)
	for i := 0; i < pbt.IntRange(r, 1, 5); i++ {
		entries = append(entries, pbt.RawObjectEntry{
			Key: pbt.Pick(r, privateNoiseKeys...),
			Raw: pbt.RandomJSONValue(r, 2),
		})
	}
	return pbt.BuildRawJSONObject(entries)
}

func bytesToStrings(xs [][]byte) []string {
	out := make([]string, len(xs))
	for i, b := range xs {
		out[i] = string(b)
	}
	return out
}

func assertOnlyAllowedKeys(obj gjson.Result, allowed map[string]responseField, context string) error {
	var err error
	obj.ForEach(func(k, _ gjson.Result) bool {
		if _, ok := allowed[k.String()]; !ok {
			err = fmt.Errorf("%s leaked non-allowlisted key %q in %s", context, k.String(), obj.Raw)
			return false
		}
		return true
	})
	return err
}

func TestPBT_SanitizeResponsesResponseAndCompaction(t *testing.T) {
	pbt.ForAll(t, "responses_response_projection", 300, func(r *rand.Rand) []byte {
		return genResponsesPayload(r, false)
	}, nil, func(payload []byte) error {
		orig := append([]byte(nil), payload...)
		audit := relaycommon.NewResponsesSanitizeAudit()
		out := SanitizeResponsesResponse(payload, nil, audit)
		if !bytes.Equal(payload, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("output invalid JSON: %s", out)
		}
		parsed := gjson.ParseBytes(out)
		if err := assertOnlyAllowedKeys(parsed, responseSchemas["response"], "response"); err != nil {
			return err
		}
		// Check usage strictly allowlisted
		usage := parsed.Get("usage")
		if usage.IsObject() {
			for _, bad := range []string{"billing_usage", "provider_usage", "rate_limits", "input_tokens_details.cache_write_tokens", "input_tokens_details.cache_creation_input_tokens", "input_tokens_details.secret", "output_tokens_details.internal_detail"} {
				if usage.Get(bad).Exists() {
					return fmt.Errorf("usage leaked %q: %s", bad, usage.Raw)
				}
			}
		}
		// Check output items contain no unknown item types or leaked fields
		for _, item := range parsed.Get("output").Array() {
			itemType := item.Get("type").String()
			schema := itemSchemas[itemType]
			if schema == nil {
				return fmt.Errorf("unknown item type %q survived", itemType)
			}
			if err := assertOnlyAllowedKeys(item, schema, "item."+itemType); err != nil {
				return err
			}
		}
		// Idempotency
		out2 := SanitizeResponsesResponse(out, nil, nil)
		if !bytes.Equal(out, out2) {
			return fmt.Errorf("not idempotent:\nfirst:  %s\nsecond: %s", out, out2)
		}
		return nil
	})

	pbt.ForAll(t, "responses_compaction_projection", 300, func(r *rand.Rand) []byte {
		return genResponsesPayload(r, true)
	}, nil, func(payload []byte) error {
		orig := append([]byte(nil), payload...)
		out := SanitizeResponsesCompactionResponse(payload, relaycommon.NewResponsesSanitizeAudit())
		if !bytes.Equal(payload, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("output invalid JSON: %s", out)
		}
		if err := assertOnlyAllowedKeys(gjson.ParseBytes(out), responseSchemas["compact"], "compact"); err != nil {
			return err
		}
		if !bytes.Equal(out, SanitizeResponsesCompactionResponse(out, nil)) {
			return fmt.Errorf("compaction projection not idempotent")
		}
		return nil
	})
}

func TestPBT_SanitizeResponsesEventKeepAliveAndCodexTurnState(t *testing.T) {
	// Property A: SSE-Keep-Alive is ALWAYS dropped regardless of event type or fields.
	pbt.ForAll(t, "responses_drop_sse_keep_alive", 250, func(r *rand.Rand) []byte {
		evType := pbt.Pick(r, "response.output_text.delta", "response.output_item.added", "response.in_progress", "response.completed")
		deltaRaw, _ := json.Marshal(pbt.UTF8String(r, 0, 20))
		return []byte(fmt.Sprintf(`{"type":%q,"item_id":"SSE-Keep-Alive","output_index":%d,"delta":%s,"extra":%s}`,
			evType, pbt.IntRange(r, 0, 5), string(deltaRaw), string(pbt.RandomJSONValue(r, 1))))
	}, nil, func(frame []byte) error {
		audit := relaycommon.NewResponsesSanitizeAudit()
		if got := SanitizeResponsesEvent(frame, nil, audit); got != nil {
			return fmt.Errorf("SSE-Keep-Alive frame not dropped: %s", got)
		}
		return nil
	})

	// Property B: codex.response.metadata forwards x-codex-turn-state ONLY to
	// codex_cli User-Agent (<=1024 bytes) and NEVER forwards rate_limits or other headers.
	type codexCase struct {
		UA        string
		TurnState string
		Seq       int
		ExtraHdr  string
	}
	pbt.ForAll(t, "responses_codex_turn_state_policy", 300, func(r *rand.Rand) codexCase {
		ua := pbt.Pick(r,
			"codex_cli_rs/0.169.0",
			"CODEX_CLI/1.0",
			"  codex_cli_test  ",
			"codex_cli_"+strings.Repeat("a", 1030), // > 1024 bytes => must reject
			"curl/8.0.0",
			"python-httpx/0.27",
			"OpenAI/JS 4.0",
			"my-codex_cli",
			"",
		)
		ts := pbt.Pick(r, "", "turn_"+pbt.AlphaNum(r, 4, 16), pbt.UTF8String(r, 1, 10))
		return codexCase{
			UA:        ua,
			TurnState: ts,
			Seq:       pbt.IntRange(r, 0, 100),
			ExtraHdr:  pbt.AlphaNum(r, 3, 12),
		}
	}, nil, func(tc codexCase) error {
		tsRaw, _ := json.Marshal(tc.TurnState)
		frame := []byte(fmt.Sprintf(`{"type":"codex.response.metadata","sequence_number":%d,"rate_limits":{"rpm":100},"headers":{"x-codex-turn-state":%s,"x-upstream-secret":%q,"x-ratelimit-remaining":"99"}}`,
			tc.Seq, string(tsRaw), tc.ExtraHdr))
		echo := (*ResponsesEchoFields)(nil).AllowCodexTurnState(tc.UA)
		got := SanitizeResponsesEvent(frame, echo, relaycommon.NewResponsesSanitizeAudit())

		uaTrim := strings.TrimSpace(tc.UA)
		wantAllow := len(tc.UA) <= 1024 && len(uaTrim) >= len("codex_cli") && strings.EqualFold(uaTrim[:len("codex_cli")], "codex_cli") && tc.TurnState != ""
		if !wantAllow {
			if got != nil {
				return fmt.Errorf("expected nil for UA=%q turnState=%q, got %s", tc.UA, tc.TurnState, got)
			}
			return nil
		}
		if got == nil {
			return fmt.Errorf("expected metadata forwarded for Codex UA=%q turnState=%q", tc.UA, tc.TurnState)
		}
		if gjson.GetBytes(got, "rate_limits").Exists() || gjson.GetBytes(got, "headers.x-upstream-secret").Exists() || gjson.GetBytes(got, "headers.x-ratelimit-remaining").Exists() {
			return fmt.Errorf("codex metadata leaked forbidden fields: %s", got)
		}
		if gjson.GetBytes(got, "headers.x-codex-turn-state").String() != tc.TurnState {
			return fmt.Errorf("turn state mismatch: got %q want %q", gjson.GetBytes(got, "headers.x-codex-turn-state").String(), tc.TurnState)
		}
		return nil
	})

	// Property C: Arbitrary unknown event types (including rate_limits events) are ALWAYS dropped.
	pbt.ForAll(t, "responses_unknown_events_dropped", 250, func(r *rand.Rand) []byte {
		name := pbt.Pick(r, "rate_limits.updated", "codex.rate_limits", "upstream.keepalive", "response."+pbt.AlphaNum(r, 5, 10), pbt.AlphaNum(r, 1, 15))
		if allowedEvents[name] || name == "codex.response.metadata" {
			name = "unknown." + name
		}
		return []byte(fmt.Sprintf(`{"type":%q,"rate_limits":{"tokens":1},"data":%s}`, name, string(pbt.RandomJSONValue(r, 1))))
	}, nil, func(frame []byte) error {
		echo := (*ResponsesEchoFields)(nil).AllowCodexTurnState("codex_cli/1.0")
		if got := SanitizeResponsesEvent(frame, echo, relaycommon.NewResponsesSanitizeAudit()); got != nil {
			return fmt.Errorf("unknown event survived: %s", got)
		}
		return nil
	})
}

func FuzzSanitizeResponsesResponse(f *testing.F) {
	f.Add([]byte(`{"id":"resp_1","object":"response","rate_limits":{"a":1},"usage":{"input_tokens":1,"billing_usage":{"x":2}}}`))
	f.Add([]byte(`{"type":"response.output_text.delta","item_id":"SSE-Keep-Alive","delta":"x"}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, data []byte) {
		orig := append([]byte(nil), data...)
		out := SanitizeResponsesResponse(data, nil, relaycommon.NewResponsesSanitizeAudit())
		if !bytes.Equal(data, orig) {
			t.Fatal("SanitizeResponsesResponse mutated input")
		}
		if gjson.ValidBytes(data) && gjson.ParseBytes(data).IsObject() {
			if !gjson.ValidBytes(out) {
				t.Fatalf("invalid JSON output: %s", out)
			}
			if gjson.GetBytes(out, "rate_limits").Exists() || gjson.GetBytes(out, "provider_usage").Exists() {
				t.Fatalf("leaked private key: %s", out)
			}
		}
	})
}

// ============================================================================
// 3. Compatible Chat native_finish_reason Stripping (commit 99e9de96)
// ============================================================================

func TestPBT_CleanChatChoicesStripsNativeFinishReason(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pbt.ForAll(t, "chat_strip_native_finish_reason", 300, func(r *rand.Rand) []byte {
		numChoices := pbt.IntRange(r, 1, 4)
		var choices []string
		for i := 0; i < numChoices; i++ {
			msgText := pbt.UTF8String(r, 0, 16)
			if pbt.Bool(r) {
				msgText += " native_finish_reason stays in text"
			}
			msgRaw, _ := json.Marshal(msgText)
			var cEntries []pbt.RawObjectEntry
			cEntries = append(cEntries,
				pbt.RawObjectEntry{Key: "index", Raw: []byte(fmt.Sprintf("%d", i))},
				pbt.RawObjectEntry{Key: "message", Raw: []byte(`{"role":"assistant","content":` + string(msgRaw) + `}`)},
				pbt.RawObjectEntry{Key: "finish_reason", Raw: []byte(`"stop"`)},
			)
			// Add 0..2 native_finish_reason keys (including duplicates)
			for dup := 0; dup < pbt.IntRange(r, 0, 2); dup++ {
				cEntries = append(cEntries, pbt.RawObjectEntry{
					Key: "native_finish_reason",
					Raw: []byte(`"` + pbt.Pick(r, "STOP", "MAX_TOKENS", "END_TURN", "SAFETY") + `"`),
				})
			}
			choices = append(choices, string(pbt.BuildRawJSONObject(cEntries)))
		}
		return []byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[` + strings.Join(choices, ",") + `]}`)
	}, nil, func(body []byte) error {
		orig := append([]byte(nil), body...)
		c, _ := gin.CreateTestContext(nil)
		out := cleanChatChoices(c, body)
		if !bytes.Equal(body, orig) {
			return fmt.Errorf("input slice mutated")
		}
		if !gjson.ValidBytes(out) {
			return fmt.Errorf("invalid JSON output: %s", out)
		}
		parsed := gjson.ParseBytes(out)
		for idx, ch := range parsed.Get("choices").Array() {
			if ch.Get("native_finish_reason").Exists() {
				return fmt.Errorf("choice %d still has native_finish_reason: %s", idx, ch.Raw)
			}
			// Content must be preserved byte-for-byte
			origContent := gjson.GetBytes(orig, fmt.Sprintf("choices.%d.message.content", idx)).String()
			if ch.Get("message.content").String() != origContent {
				return fmt.Errorf("choice %d content changed", idx)
			}
		}
		// Idempotent
		out2 := cleanChatChoices(c, out)
		if !bytes.Equal(out, out2) {
			return fmt.Errorf("cleanChatChoices not idempotent")
		}
		return nil
	})
}
