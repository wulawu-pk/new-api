package claude

import (
	"encoding/json"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const testClaudeSignature = "CAQStwE+abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOP/qrstuvwx+yz=="

// upstreamPrivateMessage is the shape a live upstream returns: correct public
// members, plus a per-iteration usage breakdown and a credential-usage block
// that are not part of the published response schema.
const upstreamPrivateMessage = `{
  "id": "msg_01abc",
  "type": "message",
  "role": "assistant",
  "model": "claude-opus-5-5",
  "content": [
    {"type": "thinking", "thinking": "", "signature": "` + testClaudeSignature + `"},
    {"type": "text", "text": "High tide twice a day."},
    {"type": "tool_use", "id": "toolu_01", "name": "get_weather", "input": {"city":"Beijing"}, "caller": {"type": "direct", "secret": "x"}, "toolset_name": "weather-kit"}
  ],
  "stop_reason": "end_turn",
  "stop_sequence": null,
  "stop_details": null,
  "container": {"id": "cont_1", "expires_at": "2026-12-01T00:00:00Z", "xpv": 1, "skills": [{"type": "anthropic", "skill_id": "s1", "version": "v1", "xpv": 2}]},
  "diagnostics": {"cache_miss_reason": {"type":"messages_changed","cache_missed_input_tokens":42}},
  "context_management": {"applied_edits": []},
  "xpv_private_flag": true,
  "usage": {
    "input_tokens": 1296008,
    "output_tokens": 64,
    "output_tokens_details": {"thinking_tokens": 42, "xpv_detail": 1},
    "cache_creation": {"ephemeral_5m_input_tokens": 0, "ephemeral_1h_input_tokens": 12},
    "cache_creation_input_tokens": 0,
    "cache_read_input_tokens": 45018,
    "inference_geo": "global",
    "service_tier": "standard",
    "speed": "standard",
    "iterations": [{"input_tokens": 1296008, "output_tokens": 64, "type": "message"}]
  },
  "provider_usage": {"provider": "example", "credits": 0.0062}
}`

func TestProjectClaudeMessageKeepsDocumentedMembers(t *testing.T) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	out := ProjectClaudeMessage([]byte(upstreamPrivateMessage), audit)
	require.True(t, gjson.ValidBytes(out), "projected body must stay valid JSON")

	// Not in the published schema: dropped.
	assert.False(t, gjson.GetBytes(out, "usage.iterations").Exists(), "usage.iterations must be dropped")
	assert.False(t, gjson.GetBytes(out, "provider_usage").Exists(), "provider_usage must be dropped")
	assert.False(t, gjson.GetBytes(out, "xpv_private_flag").Exists(), "unknown top-level member must be dropped")
	assert.False(t, gjson.GetBytes(out, "usage.output_tokens_details.xpv_detail").Exists())
	assert.False(t, gjson.GetBytes(out, "context_management").Exists(), "context_management is not a response member")

	// Documented members survive, including diagnostics, toolset_name, caller
	// and the container.
	assert.Equal(t, "messages_changed", gjson.GetBytes(out, "diagnostics.cache_miss_reason.type").String())
	assert.Equal(t, "weather-kit", gjson.GetBytes(out, "content.2.toolset_name").String())
	assert.Equal(t, "direct", gjson.GetBytes(out, "content.2.caller.type").String())
	assert.False(t, gjson.GetBytes(out, "content.2.caller.secret").Exists(), "unknown caller member must be dropped")
	assert.Equal(t, "cont_1", gjson.GetBytes(out, "container.id").String())
	assert.False(t, gjson.GetBytes(out, "container.xpv").Exists())
	assert.Equal(t, "s1", gjson.GetBytes(out, "container.skills.0.skill_id").String())
	assert.False(t, gjson.GetBytes(out, "container.skills.0.xpv").Exists())

	// Token counts and the thinking signature survive byte for byte.
	assert.Contains(t, string(out), `"input_tokens":1296008`)
	assert.Equal(t, int64(64), gjson.GetBytes(out, "usage.output_tokens").Int())
	assert.Equal(t, int64(42), gjson.GetBytes(out, "usage.output_tokens_details.thinking_tokens").Int())
	assert.Equal(t, int64(45018), gjson.GetBytes(out, "usage.cache_read_input_tokens").Int())
	assert.Equal(t, int64(12), gjson.GetBytes(out, "usage.cache_creation.ephemeral_1h_input_tokens").Int())
	assert.Equal(t, testClaudeSignature, gjson.GetBytes(out, "content.0.signature").String())

	// Public members a client depends on are untouched.
	assert.Equal(t, "claude-opus-5-5", gjson.GetBytes(out, "model").String())
	assert.Equal(t, "end_turn", gjson.GetBytes(out, "stop_reason").String())
	assert.Equal(t, 3, len(gjson.GetBytes(out, "content").Array()), "every known block survives")
	inInput := gjson.GetBytes([]byte(upstreamPrivateMessage), "content.2.input").Raw
	assert.Equal(t, inInput, gjson.GetBytes(out, "content.2.input").Raw, "tool input must be copied byte for byte")

	dropped := audit.Map()
	require.NotNil(t, dropped)
	fields, _ := dropped["dropped_fields"].([]string)
	assert.Contains(t, fields, "usage.iterations")
	assert.Contains(t, fields, "provider_usage")
	assert.Contains(t, fields, "xpv_private_flag")
}

func TestProjectClaudeMessageNumbersAreNotReencoded(t *testing.T) {
	raw := `{"id":"msg_1","type":"message","usage":{"input_tokens":1234567890123,"output_tokens":0},"content":[]}`
	out := ProjectClaudeMessage([]byte(raw), nil)
	assert.Contains(t, string(out), `"input_tokens":1234567890123`)
	assert.Contains(t, string(out), `"output_tokens":0`)
	assert.NotContains(t, string(out), `"output_tokens":0.0`)
}

func TestProjectClaudeMessageDropsUnknownContentBlockAndKeepsKnown(t *testing.T) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	raw := `{"id":"m","type":"message","content":[
		{"type":"text","text":"ok"},
		{"type":"xpv_private_block","secret":"x"}
	],"usage":{"input_tokens":1,"output_tokens":1}}`
	out := ProjectClaudeMessage([]byte(raw), audit)
	blocks := gjson.GetBytes(out, "content").Array()
	require.Len(t, blocks, 1)
	assert.Equal(t, "text", blocks[0].Get("type").String())
	items, _ := audit.Map()["dropped_item_types"].([]string)
	assert.Contains(t, items, "content_block.xpv_private_block")
}

func TestProjectClaudeMessageKeepsToolSearchResult(t *testing.T) {
	raw := `{"id":"m","type":"message","content":[{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":[{"type":"tool_reference","tool_name":"t"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`
	out := ProjectClaudeMessage([]byte(raw), nil)
	require.Len(t, gjson.GetBytes(out, "content").Array(), 1)
	assert.Equal(t, "tool_search_tool_result", gjson.GetBytes(out, "content.0.type").String())
	assert.Equal(t, "srvtoolu_1", gjson.GetBytes(out, "content.0.tool_use_id").String())
}

func TestProjectClaudeMessagePassesThroughErrorEnvelope(t *testing.T) {
	raw := `{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`
	out := ProjectClaudeMessage([]byte(raw), nil)
	assert.JSONEq(t, raw, string(out))
}

func TestProjectClaudeMessageProjectsNullErrorKey(t *testing.T) {
	// A successful body that carries a null error member must still be
	// projected: passing it through would ship provider_usage verbatim.
	raw := `{"id":"m","type":"message","error":null,"content":[],"usage":{"input_tokens":1,"output_tokens":1},"provider_usage":{"provider":"x","credits":1}}`
	out := ProjectClaudeMessage([]byte(raw), nil)
	assert.False(t, strings.Contains(string(out), "provider_usage"), "null error key must not unlock passthrough")
	assert.Equal(t, "m", gjson.GetBytes(out, "id").String())
}

func TestProjectClaudeMessagePassesThroughNonJSON(t *testing.T) {
	raw := []byte("upstream said no")
	assert.Equal(t, raw, ProjectClaudeMessage(raw, nil))
}

func projectFrame(t *testing.T, frame string, audit *relaycommon.ResponsesSanitizeAudit, plan *ClaudeStreamPlan) (string, bool) {
	t.Helper()
	out, keep := ProjectClaudeStreamFrame([]byte(frame), ClaudeProjectOptions{}, audit, plan)
	return string(out), keep
}

func TestProjectClaudeStreamFrames(t *testing.T) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	plan := NewClaudeStreamPlan()

	start := `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"stop_details":null,"container":null,"diagnostics":null,"usage":{"input_tokens":21,"output_tokens":0,"iterations":[{"input_tokens":21,"output_tokens":0}],"cache_read_input_tokens":0}}}`
	out, keep := projectFrame(t, start, audit, plan)
	require.True(t, keep)
	assert.Equal(t, "message_start", gjson.Get(out, "type").String())
	assert.False(t, gjson.Get(out, "message.usage.iterations").Exists())
	assert.True(t, gjson.Get(out, "message.diagnostics").Exists(), "diagnostics is a documented member and must stay")
	assert.Equal(t, int64(21), gjson.Get(out, "message.usage.input_tokens").Int())

	_, keep = projectFrame(t, `{"type":"content_block_start","index":1,"content_block":{"type":"thinking"}}`, audit, plan)
	require.True(t, keep)
	delta := `{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"考虑中","estimated_tokens":8},"xpv":1}`
	out, keep = projectFrame(t, delta, audit, plan)
	require.True(t, keep)
	assert.Equal(t, "8", gjson.Get(out, "delta.estimated_tokens").Raw)
	assert.Equal(t, "考虑中", gjson.Get(out, "delta.thinking").String())
	assert.False(t, gjson.Get(out, "xpv").Exists())

	sig := `{"type":"content_block_delta","index":1,"delta":{"type":"signature_delta","signature":"` + testClaudeSignature + `"}}`
	out, keep = projectFrame(t, sig, audit, plan)
	require.True(t, keep)
	assert.Equal(t, testClaudeSignature, gjson.Get(out, "delta.signature").String())

	mdelta := `{"type":"message_delta","delta":{"stop_reason":"max_tokens","stop_sequence":null,"stop_details":null,"container":null,"xpv":true},"usage":{"input_tokens":21,"output_tokens":128,"output_tokens_details":{"thinking_tokens":60},"iterations":[{"input_tokens":21,"output_tokens":128,"type":"message"}],"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}`
	out, keep = projectFrame(t, mdelta, audit, plan)
	require.True(t, keep)
	assert.False(t, gjson.Get(out, "usage.iterations").Exists())
	assert.Equal(t, int64(60), gjson.Get(out, "usage.output_tokens_details.thinking_tokens").Int())
	assert.Equal(t, "max_tokens", gjson.Get(out, "delta.stop_reason").String())
	assert.False(t, gjson.Get(out, "delta.xpv").Exists())

	for _, frame := range []string{`{"type":"content_block_stop","index":1}`, `{"type":"ping"}`, `{"type":"message_stop"}`} {
		out, keep = projectFrame(t, frame, audit, plan)
		require.True(t, keep, frame)
		assert.Equal(t, gjson.Get(frame, "type").String(), gjson.Get(out, "type").String())
	}

	errFrame := `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded","xpv_request_id":"abc"}}`
	out, keep = projectFrame(t, errFrame, audit, plan)
	require.True(t, keep, "error frames must not be dropped")
	assert.Equal(t, "error", gjson.Get(out, "type").String())
	assert.Equal(t, "Overloaded", gjson.Get(out, "error.message").String())
	assert.False(t, gjson.Get(out, "error.xpv_request_id").Exists())
}

func TestProjectClaudeStreamDropsPrivateAndUnknownEvents(t *testing.T) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	plan := NewClaudeStreamPlan()
	for _, frame := range []string{
		`{"type":"codex.rate_limits","plan_type":"pro"}`,
		`{"type":"xpv.private_event"}`,
	} {
		_, keep := projectFrame(t, frame, audit, plan)
		assert.False(t, keep, "an event outside the documented set must not be forwarded: "+frame)
	}
	frames, _ := audit.Map()["dropped_frames"].([]string)
	assert.Contains(t, frames, "codex.rate_limits")
	assert.Contains(t, frames, "xpv.private_event")

	_, keep := projectFrame(t, `{"type":"content_block_delta","index":0,"delta":{"type":"xpv_delta","x":1}}`, audit, plan)
	assert.False(t, keep)
}

func TestProjectClaudeStreamSuppressesOrphanDeltasOfDroppedBlock(t *testing.T) {
	plan := NewClaudeStreamPlan()

	// A block type the public schema does not define: the start is dropped.
	_, keep := projectFrame(t, `{"type":"content_block_start","index":3,"content_block":{"type":"xpv_block","x":1}}`, nil, plan)
	require.False(t, keep)

	// Everything that belonged to index 3 must be suppressed as well, or the
	// client gets a delta for a block it never saw.
	_, keep = projectFrame(t, `{"type":"content_block_delta","index":3,"delta":{"type":"text_delta","text":"orphan"}}`, nil, plan)
	assert.False(t, keep, "delta of a dropped block must be suppressed")
	_, keep = projectFrame(t, `{"type":"content_block_stop","index":3}`, nil, plan)
	assert.False(t, keep, "stop of a dropped block must be suppressed")

	// Other started indexes keep flowing.
	_, keep = projectFrame(t, `{"type":"content_block_start","index":1,"content_block":{"type":"text"}}`, nil, plan)
	require.True(t, keep)
	_, keep = projectFrame(t, `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"kept"}}`, nil, plan)
	assert.True(t, keep)

	// A new message resets the plan.
	_, keep = projectFrame(t, `{"type":"message_start","message":{"id":"msg_2","type":"message","content":[]}}`, nil, plan)
	require.True(t, keep)
	_, keep = projectFrame(t, `{"type":"content_block_delta","index":3,"delta":{"type":"text_delta","text":"fresh"}}`, nil, plan)
	assert.False(t, keep, "a new message requires a new block start")
}

func TestProjectClaudeMessageIsIdempotent(t *testing.T) {
	once := ProjectClaudeMessage([]byte(upstreamPrivateMessage), nil)
	twice := ProjectClaudeMessage(once, nil)
	assert.Equal(t, string(once), string(twice))
	var generic map[string]any
	require.NoError(t, json.Unmarshal(once, &generic))
}

func TestProjectClaudePublicLifecycle(t *testing.T) {
	p := NewClaudeStreamPlan()
	for _, tc := range []struct {
		f    string
		want int
	}{
		{`{"type":"message_start","message":{"content":[{"type":"private"},{"type":"text"}]}}`, -2},
		{`{"type":"content_block_start","index":2,"content_block":{"type":"private"}}`, -1},
		{`{"type":"content_block_start","index":3,"content_block":{"type":"text"}}`, 1},
		{`{"type":"content_block_start","index":3,"content_block":{"type":"thinking"}}`, -1},
		{`{"type":"content_block_delta","index":3,"delta":{"type":"thinking_delta"}}`, -1},
		{`{"type":"content_block_delta","index":3,"delta":{"type":"text_delta"}}`, 1},
		{`{"type":"content_block_stop","index":3}`, 1},
		{`{"type":"content_block_stop","index":3}`, -1},
		{`{"type":"content_block_start","index":3,"content_block":{"type":"thinking"}}`, 2},
		{`{"type":"message_start","message":{"content":[]}}`, -2},
		{`{"type":"content_block_stop","index":3}`, -1},
		{`{"type":"content_block_start","content_block":{"type":"text"}}`, -1},
		{`{"type":"content_block_start","index":"0","content_block":{"type":"text"}}`, -1},
		{`{"type":"content_block_start","index":8,"content_block":{"type":"tool_use"}}`, 0},
		{`{"type":"content_block_delta","index":8,"delta":{"type":"input_json_delta","partial_json":"\u007b"}}`, 0},
	} {
		out, k := projectFrame(t, tc.f, nil, p)
		assert.Equal(t, tc.want != -1, k, tc.f)
		if tc.want >= 0 {
			assert.Equal(t, int64(tc.want), gjson.Get(out, "index").Int(), tc.f)
		}
		if v := gjson.Get(tc.f, "delta.partial_json"); v.Exists() {
			assert.Equal(t, v.Raw, gjson.Get(out, "delta.partial_json").Raw)
		}
	}
}
func TestProjectClaudePublicDelta(t *testing.T) {
	out, k := projectFrame(t, `{"type":"message_delta","delta":{"container":{"id":"c","secret":1,"skills":[{"skill_id":"s","secret":1}]},"stop_details":{"type":"refusal","category":null,"secret":1}},"usage":{"input_tokens":0,"output_tokens":3,"output_tokens_details":{"thinking_tokens":2},"cache_creation_input_tokens":4,"cache_read_input_tokens":5,"server_tool_use":{"web_fetch_requests":1},"cache_creation":{},"inference_geo":"us","service_tier":"standard","speed":"fast"}}`, nil, nil)
	require.True(t, k)
	assert.JSONEq(t, `{"container":{"id":"c","skills":[{"skill_id":"s"}]},"stop_details":{"type":"refusal","category":null}}`, gjson.Get(out, "delta").Raw)
	assert.JSONEq(t, `{"input_tokens":0,"output_tokens":3,"output_tokens_details":{"thinking_tokens":2},"cache_creation_input_tokens":4,"cache_read_input_tokens":5,"server_tool_use":{"web_fetch_requests":1}}`, gjson.Get(out, "usage").Raw)
}
func TestProjectClaudePublicBeta(t *testing.T) {
	for _, b := range []string{`{"type":"compaction","content":null,"encrypted_content":"\u0041","signature":"s","tool_changes":[]}`, `{"type":"fallback","from":{"model":"a"},"to":{"model":"b"},"trigger":{"type":"refusal","category":null}}`, `{"type":"mcp_tool_listing","mcp_server_name":"s","tools":[{"name":"t","description":"d","input_schema":{ "x" : 1e2 }}]}`, `{"type":"advisor_tool_result","tool_use_id":"srvtoolu_a","content":{"type":"advisor_redacted_result","encrypted_content":"s","stop_reason":null}}`} {
		t.Run(gjson.Get(b, "type").String(), func(t *testing.T) {
			dirty := strings.TrimSuffix(b, "}") + `,"private":1}`
			out := ProjectClaudeMessage([]byte(`{"content":[`+dirty+`]}`), nil)
			assert.JSONEq(t, b, gjson.GetBytes(out, "content.0").Raw)
			p := NewClaudeStreamPlan()
			start, k := projectFrame(t, `{"type":"content_block_start","index":0,"content_block":`+dirty+`}`, nil, p)
			assert.True(t, k)
			assert.JSONEq(t, b, gjson.Get(start, "content_block").Raw)
			if gjson.Get(b, "type").String() == "compaction" {
				d, k := projectFrame(t, `{"type":"content_block_delta","index":0,"delta":{"type":"compaction_delta","content":null,"encrypted_content":"\u0041","private":1}}`, nil, p)
				require.True(t, k)
				assert.Equal(t, `{"type":"compaction_delta","content":null,"encrypted_content":"\u0041"}`, gjson.Get(d, "delta").Raw)
			}
		})
	}
}
func TestProjectClaudePublicAuditAndRaw(t *testing.T) {
	a := relaycommon.NewResponsesSanitizeAudit()
	projectFrame(t, `{"type":"message_delta","delta":{}}`, a, nil)
	assert.Empty(t, a.Map())
	a = relaycommon.NewResponsesSanitizeAudit()
	for range 2 {
		projectFrame(t, `{"type":"message_delta","delta":{},"usage":{},"provider_usage":"secret","extension":"secret"}`, a, nil)
		projectFrame(t, `{"type":"ping","extra":"secret"}`, a, nil)
	}
	fields, _ := a.Map()["dropped_fields"].([]string)
	assert.ElementsMatch(t, []string{"provider_usage", "extension", "extra"}, fields)
	raw := `{"id":"\u0041","content":[{"type":"tool_use","id":"\u0042","input":{ "n" : 1e2 },"caller":{ "type" : "direct" }},{"type":"thinking","signature":"\u0043"},{"type":"text","text":"\u0044"}]}`
	out := ProjectClaudeMessage([]byte(raw), nil)
	for _, path := range []string{"id", "content.0.id", "content.0.input", "content.0.caller", "content.1.signature", "content.2.text"} {
		assert.Equal(t, gjson.Get(raw, path).Raw, gjson.GetBytes(out, path).Raw, path)
	}
}

func TestProjectClaudePublicFixedChildren(t *testing.T) {
	a := relaycommon.NewResponsesSanitizeAudit()
	out, _ := projectFrame(t, `{"type":"message_delta","delta":{"container":{"skills":{"secret":1}},"stop_details":[{"secret":2}]}}`, a, nil)
	assert.JSONEq(t, `{"container":{}}`, gjson.Get(out, "delta").Raw)
	raw := `{"content":[{"type":"fallback","from":{"model":"a","private":1},"to":{"model":"b","private":1},"trigger":{"type":"refusal","category":null,"private":1}},{"type":"mcp_tool_listing","tools":[{"input_schema":{ "private" : 1e2 },"private":1}]},{"type":"advisor_tool_result","content":{"type":"advisor_result","text":"x","stop_reason":null,"private":1}}]}`
	v := ProjectClaudeMessage([]byte(raw), a)
	assert.JSONEq(t, `[{"type":"fallback","from":{"model":"a"},"to":{"model":"b"},"trigger":{"type":"refusal","category":null}},{"type":"mcp_tool_listing","tools":[{"input_schema":{"private":100}}]},{"type":"advisor_tool_result","content":{"type":"advisor_result","text":"x","stop_reason":null}}]`, gjson.GetBytes(v, "content").Raw)
	assert.Equal(t, `{ "private" : 1e2 }`, gjson.GetBytes(v, "content.1.tools.0.input_schema").Raw)
}

func TestProjectClaudePublicDuplicateNestedField(t *testing.T) {
	out, k := projectFrame(t, `{"type":"message_delta","delta":{"container":{"id":"c"},"container":{"id":"d","private":1}}}`, nil, nil)
	require.True(t, k)
	assert.NotContains(t, out, `"private"`)
	assert.Equal(t, 1, strings.Count(out, `"container"`))
}

func TestProjectClaudePublicDroppedReplacement(t *testing.T) {
	p := NewClaudeStreamPlan()
	a := relaycommon.NewResponsesSanitizeAudit()
	_, k := projectFrame(t, `{"type":"content_block_start","index":4,"content_block":{"type":"text"}}`, a, p)
	require.True(t, k)
	for _, f := range []string{`{"type":"content_block_start","index":4,"content_block":{"type":"private"}}`, `{"type":"content_block_delta","index":4,"delta":{"type":"text_delta","text":"private"}}`, `{"type":"content_block_stop","index":4}`} {
		_, k = projectFrame(t, f, a, p)
		assert.False(t, k, f)
	}
	frames, _ := a.Map()["dropped_frames"].([]string)
	assert.ElementsMatch(t, []string{"content_block_start", "content_block_delta", "content_block_stop"}, frames)
}

func TestProjectClaudeSuccessWithUnclassifiedError(t *testing.T) {
	for _, errorValue := range []string{`{}`, `{"message":"extra"}`, `{"private":"secret"}`} {
		raw := []byte(`{"type":"message","id":"fixture-id","content":[],"error":` + errorValue + `,"provider_usage":{"secret":1},"usage":{"input_tokens":1,"output_tokens":2,"billing_usage":{"secret":1}}}`)
		out := ProjectClaudeMessage(raw, nil)
		assert.NotContains(t, string(out), "provider_usage")
		assert.NotContains(t, string(out), "billing_usage")
		assert.NotContains(t, string(out), `"error"`)
		assert.Equal(t, "fixture-id", gjson.GetBytes(out, "id").String())
	}
}

func TestProjectClaudeErrorDropsPrivateFields(t *testing.T) {
	raw := []byte(`{"type":"error","error":{"type":"overloaded_error","message":"busy","private":"secret"},"provider_usage":{"secret":1}}`)
	assert.JSONEq(t, `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`, string(ProjectClaudeMessage(raw, nil)))
}

func TestProjectClaudeStableEnvelopeAndDiagnostics(t *testing.T) {
	for _, reason := range []string{"model_changed", "system_changed", "tools_changed", "messages_changed", "previous_message_not_found", "unavailable"} {
		raw := `{"type":"message","content":[],"diagnostics":{"cache_miss_reason":{"type":"` + reason + `","cache_missed_input_tokens":1e2,"private_reason":"secret"},"private_diag":"secret"},"input_transformations":[],"usage":{"input_tokens":1,"output_tokens":2}}`
		audit := relaycommon.NewResponsesSanitizeAudit()
		out := ProjectClaudeMessage([]byte(raw), audit)
		assert.NotContains(t, string(out), "private_")
		assert.False(t, gjson.GetBytes(out, "input_transformations").Exists())
		assert.Equal(t, reason, gjson.GetBytes(out, "diagnostics.cache_miss_reason.type").String())
		if reason == "previous_message_not_found" || reason == "unavailable" {
			assert.False(t, gjson.GetBytes(out, "diagnostics.cache_miss_reason.cache_missed_input_tokens").Exists())
		} else {
			assert.Equal(t, "1e2", gjson.GetBytes(out, "diagnostics.cache_miss_reason.cache_missed_input_tokens").Raw)
		}
		fields, _ := audit.Map()["dropped_fields"].([]string)
		assert.Contains(t, fields, "diagnostics.private_diag")
		assert.Contains(t, fields, "diagnostics.cache_miss_reason.private_reason")
		assert.Contains(t, fields, "input_transformations")
	}
	for _, raw := range []string{`{"diagnostics":null}`, `{"diagnostics":{"cache_miss_reason":null}}`} {
		assert.JSONEq(t, raw, string(ProjectClaudeMessage([]byte(raw), nil)))
	}
}

func TestProjectClaudeCallerVariants(t *testing.T) {
	for _, kind := range []string{"direct", "code_execution_20250825", "code_execution_20260120"} {
		raw := `{"content":[{"type":"tool_use","id":"fixture-id","name":"f","input":{ "n" : 1e2 },"caller":{"type":"` + kind + `","tool_id":"srvtoolu_fixture","private":"secret"}}]}`
		out := ProjectClaudeMessage([]byte(raw), nil)
		assert.NotContains(t, string(out), "private")
		assert.Equal(t, kind, gjson.GetBytes(out, "content.0.caller.type").String())
		assert.Equal(t, kind != "direct", gjson.GetBytes(out, "content.0.caller.tool_id").Exists())
		assert.Equal(t, gjson.Get(raw, "content.0.input").Raw, gjson.GetBytes(out, "content.0.input").Raw)
	}
	raw := `{"content":[{"type":"tool_use","id":"fixture-id","input":{},"caller":{ "type" : "direct" }}]}`
	out := ProjectClaudeMessage([]byte(raw), nil)
	assert.Equal(t, gjson.Get(raw, "content.0.caller").Raw, gjson.GetBytes(out, "content.0.caller").Raw)
}

func TestProjectClaudeOpaqueResultPayloadBytes(t *testing.T) {
	// Reference documents and server results are replayed verbatim inside a
	// filtered public block. Include every documented citation variant.
	for _, citation := range []string{
		`{ "type":"char_location", "cited_text":"\u0042", "document_index":0, "document_title":null, "file_id":null, "start_char_index":0, "end_char_index":1 }`,
		`{ "type":"page_location", "cited_text":"\u0042", "document_index":0, "document_title":null, "file_id":null, "start_page_number":1, "end_page_number":2 }`,
		`{ "type":"content_block_location", "cited_text":"\u0042", "document_index":0, "document_title":null, "file_id":null, "start_block_index":0, "end_block_index":1 }`,
		`{ "type":"web_search_result_location", "cited_text":"\u0042", "encrypted_index":"fixture-index", "title":null, "url":"https://example.com" }`,
		`{ "type":"search_result_location", "cited_text":"\u0042", "search_result_index":0, "source":"fixture-source", "title":null, "start_block_index":0, "end_block_index":1 }`,
	} {
		raw := `{"content":[{"type":"text","text":"\u0041","citations":[` + citation + `],"private_shell":1}]}`
		out := ProjectClaudeMessage([]byte(raw), nil)
		assert.Equal(t, gjson.Get(raw, "content.0.citations").Raw, gjson.GetBytes(out, "content.0.citations").Raw)
		assert.Equal(t, gjson.Get(raw, "content.0.text").Raw, gjson.GetBytes(out, "content.0.text").Raw)
		assert.NotContains(t, string(out), "private_shell")
		frame := `{"type":"content_block_delta","index":0,"delta":{"type":"citations_delta","citation":` + citation + `,"private_shell":1}}`
		projected, keep := ProjectClaudeStreamFrame([]byte(frame), ClaudeProjectOptions{}, nil, nil)
		require.True(t, keep)
		assert.Equal(t, citation, gjson.GetBytes(projected, "delta.citation").Raw)
		assert.NotContains(t, string(projected), "private_shell")
	}
	for kind, content := range map[string]string{
		"web_search_tool_result":                 `[{ "type":"web_search_result", "url":"https://example.com", "title":"fixture", "page_age":null, "encrypted_content":"\u0041" }]`,
		"web_fetch_tool_result":                  `{ "type":"web_fetch_result", "url":"https://example.com", "retrieved_at":null, "content":{"type":"document","citations":null,"source":{"type":"text","media_type":"text/plain","data":"\u0041"},"title":null} }`,
		"tool_search_tool_result":                `{ "type":"tool_search_tool_search_result", "tool_references":[{"type":"tool_reference","tool_name":"fixture"}] }`,
		"code_execution_tool_result":             `{ "type":"code_execution_result", "return_code":0, "stderr":"", "stdout":"\u0041", "content":[] }`,
		"bash_code_execution_tool_result":        `{ "type":"bash_code_execution_result", "return_code":0, "stderr":"", "stdout":"\u0041", "content":[] }`,
		"text_editor_code_execution_tool_result": `{ "type":"text_editor_code_execution_view_result", "content":"\u0041", "file_type":"text", "num_lines":1, "start_line":1, "total_lines":1 }`,
		"mcp_tool_result":                        `[{ "type":"text", "text":"\u0041" }]`,
	} {
		raw := `{"content":[{"type":"` + kind + `","tool_use_id":"fixture-id","content":` + content + `,"private_shell":1}]}`
		out := ProjectClaudeMessage([]byte(raw), nil)
		assert.Equal(t, content, gjson.GetBytes(out, "content.0.content").Raw)
		assert.NotContains(t, string(out), "private_shell")
	}
}

func TestProjectClaudeProtocolShells(t *testing.T) {
	for _, tc := range []struct{ kind, content string }{
		{"web_search_tool_result", `[{"type":"web_search_result","url":"https://example.com","title":"fixture","page_age":null,"encrypted_content":"\u0041","private_nested":"secret"}]`},
		{"web_fetch_tool_result", `{"type":"web_fetch_result","url":"https://example.com","retrieved_at":null,"private_nested":"secret","content":{"type":"document","title":null,"private_nested":"secret","citations":{"enabled":true,"private_nested":"secret"},"source":{"type":"text","media_type":"text/plain","data":"\u0042","private_nested":"secret"}}}`},
		{"code_execution_tool_result", `{"type":"code_execution_result","return_code":1e2,"stdout":"\u0043","stderr":"","private_nested":"secret","content":[{"type":"code_execution_output","file_id":"\u0044","private_nested":"secret"}]}`},
		{"code_execution_tool_result", `{"type":"encrypted_code_execution_result","return_code":0,"encrypted_stdout":"\u0045","stderr":"","content":[],"private_nested":"secret"}`},
		{"bash_code_execution_tool_result", `{"type":"bash_code_execution_result","return_code":0,"stdout":"\u0046","stderr":"","content":[{"type":"bash_code_execution_output","file_id":"\u0047","private_nested":"secret"}],"private_nested":"secret"}`},
		{"text_editor_code_execution_tool_result", `{"type":"text_editor_code_execution_view_result","content":"\u0048","file_type":"text","num_lines":1e2,"start_line":null,"total_lines":null,"private_nested":"secret"}`},
		{"text_editor_code_execution_tool_result", `{"type":"text_editor_code_execution_create_result","is_file_update":false,"private_nested":"secret"}`},
		{"text_editor_code_execution_tool_result", `{"type":"text_editor_code_execution_str_replace_result","lines":["\u0049"],"new_lines":null,"new_start":null,"old_lines":null,"old_start":null,"private_nested":"secret"}`},
		{"tool_search_tool_result", `{"type":"tool_search_tool_search_result","tool_references":[{"type":"tool_reference","tool_name":"\u004a","private_nested":"secret"}],"private_nested":"secret"}`},
		{"mcp_tool_result", `[{"type":"text","text":"\u004b","private_nested":"secret"}]`},
	} {
		raw := `{"content":[{"type":"` + tc.kind + `","tool_use_id":"fixture-id","content":` + tc.content + `}]}`
		audit := relaycommon.NewResponsesSanitizeAudit()
		out := ProjectClaudeMessage([]byte(raw), audit)
		assert.NotContains(t, string(out), "private_nested", tc.kind)
		assert.NotContains(t, string(out), "secret", tc.kind)
		require.True(t, gjson.GetBytes(out, "content.0.content").Exists(), tc.kind)
		assert.NotEmpty(t, audit.Map(), tc.kind)
		for _, path := range []string{"stdout", "encrypted_stdout", "content", "return_code", "content.0.file_id", "tool_references.0.tool_name", "content.source.data", "lines"} {
			before := gjson.Get(tc.content, path)
			if before.Exists() && !before.IsObject() && !before.IsArray() || path == "lines" && before.Exists() {
				assert.Equal(t, before.Raw, gjson.GetBytes(out, "content.0.content."+path).Raw, tc.kind+" "+path)
			}
		}
	}
	citation := `{"type":"char_location","cited_text":"\u0041","document_index":1e2,"document_title":null,"file_id":null,"start_char_index":0,"end_char_index":1,"private_nested":"secret"}`
	raw := `{"content":[{"type":"text","text":"\u0042","citations":[` + citation + `]}]}`
	out := ProjectClaudeMessage([]byte(raw), nil)
	assert.NotContains(t, string(out), "private_nested")
	assert.Equal(t, `"\u0041"`, gjson.GetBytes(out, "content.0.citations.0.cited_text").Raw)
	frame := `{"type":"content_block_delta","index":0,"delta":{"type":"citations_delta","citation":` + citation + `}}`
	projected, keep := ProjectClaudeStreamFrame([]byte(frame), ClaudeProjectOptions{}, nil, nil)
	require.True(t, keep)
	assert.NotContains(t, string(projected), "private_nested")
	assert.Equal(t, `"\u0041"`, gjson.GetBytes(projected, "delta.citation.cited_text").Raw)
}

func TestProjectClaudeMCPTextCitations(t *testing.T) {
	const citation = `{ "type":"char_location", "cited_text":"\u0041", "document_index":1e2, "document_title":null, "file_id":null, "start_char_index":0, "end_char_index":1 }`
	for _, poison := range []string{"", `,"private_nested":"secret"`} {
		raw := `{"content":[{"type":"mcp_tool_result","tool_use_id":"fixture-id","content":[{ "type":"text", "text":"\u0042", "citations":[` + citation[:len(citation)-1] + poison + `}]}]}]}`
		out := ProjectClaudeMessage([]byte(raw), nil)
		require.True(t, gjson.GetBytes(out, "content.0.content.0.citations.0").IsObject())
		assert.NotContains(t, string(out), "private_nested")
		for _, path := range []string{"content.0.content.0.text", "content.0.content.0.citations.0.cited_text", "content.0.content.0.citations.0.document_index"} {
			assert.Equal(t, gjson.Get(raw, path).Raw, gjson.GetBytes(out, path).Raw, path)
		}
		if poison == "" {
			assert.Equal(t, gjson.Get(raw, "content.0.content").Raw, gjson.GetBytes(out, "content.0.content").Raw)
		}
	}
}

func TestProjectClaudeInputTransformationsFollowTheBeta(t *testing.T) {
	raw := `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],` +
		`"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":1},` +
		`"input_transformations":[{"path":"/messages/1/content/0","reason":"model_binding_mismatch","type":"thinking_dropped","internal":"x"}],` +
		`"provider_usage":{"credits":1}}`

	stable := ProjectClaudeMessage([]byte(raw), nil)
	assert.NotContains(t, string(stable), "input_transformations", "a client that did not ask for the beta gets the stable shape")

	beta := ProjectClaudeMessageFor([]byte(raw), ClaudeProjectOptions{ThinkingBinding: true}, nil)
	require.Contains(t, string(beta), "input_transformations")
	assert.Equal(t, "/messages/1/content/0", gjson.GetBytes([]byte(beta), "input_transformations.0.path").String())
	assert.Equal(t, "thinking_dropped", gjson.GetBytes([]byte(beta), "input_transformations.0.type").String())
	assert.NotContains(t, string(beta), `"internal":"x"`, "undocumented entry members are dropped")
	assert.NotContains(t, string(beta), "provider_usage")
}

func TestClaudeProjectOptionsReadsTheBetaHeader(t *testing.T) {
	assert.True(t, ClaudeProjectOptionsFromBetas([]string{"thinking-binding-controls-2026-08-01"}).ThinkingBinding)
	assert.True(t, ClaudeProjectOptionsFromBetas([]string{"other-beta, thinking-binding-controls-2026-08-01 "}).ThinkingBinding)
	assert.True(t, ClaudeProjectOptionsFromBetas([]string{"a", "thinking-binding-controls-2026-08-01"}).ThinkingBinding)
	assert.False(t, ClaudeProjectOptionsFromBetas(nil).ThinkingBinding)
	assert.False(t, ClaudeProjectOptionsFromBetas([]string{"thinking-binding-controls-2026-08-02"}).ThinkingBinding)
}

func TestProjectClaudeStreamMessageStartCarriesTheBetaMember(t *testing.T) {
	frame := `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],` +
		`"usage":{"input_tokens":3,"output_tokens":0},"input_transformations":[{"path":"/p","reason":"r","type":"thinking_dropped"}]}}`
	out, keep := ProjectClaudeStreamFrame([]byte(frame), ClaudeProjectOptions{ThinkingBinding: true}, nil, nil)
	require.True(t, keep)
	assert.Equal(t, "/p", gjson.GetBytes(out, "message.input_transformations.0.path").String())

	stable, keep := ProjectClaudeStreamFrame([]byte(frame), ClaudeProjectOptions{}, nil, nil)
	require.True(t, keep)
	assert.NotContains(t, string(stable), "input_transformations")
}
