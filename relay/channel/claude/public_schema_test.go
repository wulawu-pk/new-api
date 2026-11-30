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
  "diagnostics": {"cache_miss_reason": "prefix changed"},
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
	assert.Equal(t, "prefix changed", gjson.GetBytes(out, "diagnostics.cache_miss_reason").String())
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
	out, keep := ProjectClaudeStreamFrame([]byte(frame), audit, plan)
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

	delta := `{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"考虑中"},"xpv":1}`
	out, keep = projectFrame(t, delta, audit, plan)
	require.True(t, keep)
	assert.Equal(t, "考虑中", gjson.Get(out, "delta.thinking").String())
	assert.False(t, gjson.Get(out, "xpv").Exists())

	sig := `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"` + testClaudeSignature + `"}}`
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

	for _, frame := range []string{`{"type":"message_stop"}`, `{"type":"ping"}`, `{"type":"content_block_stop","index":2}`} {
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

	// Other indexes keep flowing.
	_, keep = projectFrame(t, `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"kept"}}`, nil, plan)
	assert.True(t, keep)

	// A new message resets the plan.
	_, keep = projectFrame(t, `{"type":"message_start","message":{"id":"msg_2","type":"message","content":[]}}`, nil, plan)
	require.True(t, keep)
	_, keep = projectFrame(t, `{"type":"content_block_delta","index":3,"delta":{"type":"text_delta","text":"fresh"}}`, nil, plan)
	assert.True(t, keep, "index suppression must not leak into the next message")
}

func TestProjectClaudeMessageIsIdempotent(t *testing.T) {
	once := ProjectClaudeMessage([]byte(upstreamPrivateMessage), nil)
	twice := ProjectClaudeMessage(once, nil)
	assert.Equal(t, string(once), string(twice))
	var generic map[string]any
	require.NoError(t, json.Unmarshal(once, &generic))
}
