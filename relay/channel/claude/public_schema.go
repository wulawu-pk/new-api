package claude

// Public-schema projection for the native Anthropic Messages endpoint.
//
// Upstreams add members of their own to a /v1/messages response. Two have been
// seen on live traffic: the credential-usage block and a per-iteration token
// breakdown inside usage. Neither is part of the published response schema, and
// a client that compares our reply with the documented shape can tell the
// difference.
//
// Rule: forward every member the official reference documents (stable surface,
// plus content blocks that only the beta reference defines — a block a client
// sent must be able to round-trip), and drop everything else. Values are copied
// as raw bytes, so token counts, thinking signatures and tool inputs survive
// untouched; only the key set is decided here. Dropped keys, block types and
// frame names go to the administrator-scoped log entry, so an over-narrow list
// surfaces instead of silently eating a field a client needs.
//
// Deliberately still copied whole, with the reasoning:
//   - text.citations / citations_delta.citation are a five-way union whose
//     variants the client renders verbatim; guessing their member sets risks
//     losing document text. Revisit with golden fixtures per variant.
//   - server tool result payloads (content) are opaque result documents.

import (
	"fmt"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var claudePublicMessageFields = []string{
	"id",
	"type",
	"role",
	"model",
	"content",
	"stop_reason",
	"stop_sequence",
	"stop_details",
	"container",
	// diagnostics carries the cache-miss reason for a request that asked for
	// request-level diagnostics. Dropping it silently removed a documented
	// response member.
	"diagnostics",
	// input_transformations reports request-side repairs (for example a
	// dropped thinking block whose prefix binding no longer matched). It
	// describes the customer's own request, upstream new-api forwards it on
	// purpose, and a client that loses it sends a prefix that no longer
	// matches on its next turn.
	"input_transformations",
	"usage",
}

var claudePublicUsageFields = []string{
	"input_tokens",
	"output_tokens",
	"output_tokens_details",
	"cache_creation",
	"cache_creation_input_tokens",
	"cache_read_input_tokens",
	"inference_geo",
	"server_tool_use",
	"service_tier",
	"speed",
}

var claudePublicOutputTokensDetailsFields = []string{"thinking_tokens"}

var claudePublicCacheCreationFields = []string{
	"ephemeral_5m_input_tokens",
	"ephemeral_1h_input_tokens",
}

var claudePublicServerToolUseFields = []string{"web_fetch_requests", "web_search_requests"}

var claudePublicContainerFields = []string{"id", "expires_at", "skills"}

var claudePublicContainerSkillFields = []string{"type", "skill_id", "version"}

var claudePublicStopDetailsFields = []string{"type", "category", "explanation"}

var claudePublicCallerFields = []string{"type", "tool_id"}

// claudePublicBlockFields is keyed by content-block type. mcp_tool_use and
// mcp_tool_result are defined by the beta reference only; they stay because the
// block a client sent has to come back to it, not because we advertise the
// feature. A block whose type is absent is dropped whole: without a known shape
// there is no way to tell which of its members are public.
var claudePublicBlockFields = map[string][]string{
	"text":                                   {"type", "text", "citations"},
	"thinking":                               {"type", "thinking", "signature"},
	"redacted_thinking":                      {"type", "data"},
	"tool_use":                               {"type", "id", "name", "input", "caller", "toolset_name"},
	"server_tool_use":                        {"type", "id", "name", "input", "caller"},
	"web_search_tool_result":                 {"type", "tool_use_id", "content", "caller"},
	"web_fetch_tool_result":                  {"type", "tool_use_id", "content", "caller"},
	"tool_search_tool_result":                {"type", "tool_use_id", "content"},
	"code_execution_tool_result":             {"type", "tool_use_id", "content"},
	"bash_code_execution_tool_result":        {"type", "tool_use_id", "content"},
	"text_editor_code_execution_tool_result": {"type", "tool_use_id", "content"},
	"mcp_tool_use":                           {"type", "id", "name", "server_name", "input"},
	"mcp_tool_result":                        {"type", "tool_use_id", "is_error", "content"},
	"container_upload":                       {"type", "file_id"},
}

var claudePublicDeltaFields = map[string][]string{
	"text_delta":       {"type", "text"},
	"thinking_delta":   {"type", "thinking"},
	"signature_delta":  {"type", "signature"},
	"input_json_delta": {"type", "partial_json"},
	"citations_delta":  {"type", "citation"},
}

var claudePublicMessageDeltaFields = []string{
	"stop_reason",
	"stop_sequence",
	"stop_details",
	"container",
}

// ClaudeStreamPlan remembers which content-block indexes were dropped so the
// rest of that block's stream (deltas and the stop frame) is suppressed too. A
// client that receives a delta for an index it never saw a start for cannot
// reassemble the message.
type ClaudeStreamPlan struct {
	dropped map[int64]bool
}

// NewClaudeStreamPlan returns an empty plan.
func NewClaudeStreamPlan() *ClaudeStreamPlan { return &ClaudeStreamPlan{} }

func (p *ClaudeStreamPlan) drop(index int64) {
	if p == nil {
		return
	}
	if p.dropped == nil {
		p.dropped = map[int64]bool{}
	}
	p.dropped[index] = true
}

func (p *ClaudeStreamPlan) droppedIndex(index int64) bool {
	if p == nil {
		return false
	}
	return p.dropped[index]
}

func (p *ClaudeStreamPlan) reset() {
	if p != nil {
		p.dropped = nil
	}
}

func claudeFieldAllowed(fields []string, key string) bool {
	for _, f := range fields {
		if f == key {
			return true
		}
	}
	return false
}

// pickClaudeFields copies the allowed members of the JSON object in src into a
// fresh object, preserving each value's original bytes.
func pickClaudeFields(src []byte, fields []string, where string, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	out := []byte("{}")
	obj := gjson.ParseBytes(src)
	if !obj.IsObject() {
		if audit != nil && len(src) > 0 {
			audit.AddDroppedItemType(where + "not-an-object")
		}
		return out
	}
	obj.ForEach(func(k, v gjson.Result) bool {
		key := k.String()
		if !claudeFieldAllowed(fields, key) {
			if audit != nil {
				audit.AddDroppedField(where + key)
			}
			return true
		}
		if next, err := sjson.SetRawBytes(out, key, []byte(v.Raw)); err == nil {
			out = next
		} else if audit != nil {
			audit.AddDroppedField(where + key)
		}
		return true
	})
	return out
}

// projectClaudeStructured narrows the fixed-shape members that sit inside an
// allowed field: caller on tool blocks, container and stop_details on the
// message.
func projectClaudeStructured(obj []byte, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	if v := gjson.GetBytes(obj, "caller"); v.Exists() && v.IsObject() {
		if next, err := sjson.SetRawBytes(obj, "caller", pickClaudeFields([]byte(v.Raw), claudePublicCallerFields, "caller.", audit)); err == nil {
			obj = next
		}
	}
	if v := gjson.GetBytes(obj, "stop_details"); v.Exists() && v.IsObject() {
		if next, err := sjson.SetRawBytes(obj, "stop_details", pickClaudeFields([]byte(v.Raw), claudePublicStopDetailsFields, "stop_details.", audit)); err == nil {
			obj = next
		}
	}
	if v := gjson.GetBytes(obj, "container"); v.Exists() && v.IsObject() {
		inner := pickClaudeFields([]byte(v.Raw), claudePublicContainerFields, "container.", audit)
		if skills := gjson.GetBytes(inner, "skills"); skills.Exists() && skills.IsArray() {
			arr := []byte("[]")
			for _, skill := range skills.Array() {
				if !skill.IsObject() {
					continue
				}
				if next, err := sjson.SetRawBytes(arr, "-1", pickClaudeFields([]byte(skill.Raw), claudePublicContainerSkillFields, "container.skills.", audit)); err == nil {
					arr = next
				}
			}
			if next, err := sjson.SetRawBytes(inner, "skills", arr); err == nil {
				inner = next
			}
		}
		if next, err := sjson.SetRawBytes(obj, "container", inner); err == nil {
			obj = next
		}
	}
	return obj
}

func projectClaudeUsage(raw []byte, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	usage := gjson.ParseBytes(raw)
	if !usage.IsObject() {
		return nil
	}
	out := pickClaudeFields(raw, claudePublicUsageFields, "usage.", audit)
	for _, n := range []struct {
		key    string
		fields []string
	}{
		{"output_tokens_details", claudePublicOutputTokensDetailsFields},
		{"cache_creation", claudePublicCacheCreationFields},
		{"server_tool_use", claudePublicServerToolUseFields},
	} {
		child := gjson.GetBytes(out, n.key)
		if !child.Exists() || !child.IsObject() {
			continue
		}
		inner := pickClaudeFields([]byte(child.Raw), n.fields, "usage."+n.key+".", audit)
		if next, err := sjson.SetRawBytes(out, n.key, inner); err == nil {
			out = next
		}
	}
	return out
}

func projectClaudeBlock(block gjson.Result, audit *relaycommon.ResponsesSanitizeAudit) ([]byte, bool) {
	if !block.Exists() || !block.IsObject() {
		if audit != nil {
			audit.AddDroppedItemType("content_block.untyped")
		}
		return nil, false
	}
	blockType := gjson.GetBytes([]byte(block.Raw), "type").String()
	fields, ok := claudePublicBlockFields[blockType]
	if !ok {
		if audit != nil {
			if blockType == "" {
				audit.AddDroppedItemType("content_block.untyped")
			} else {
				audit.AddDroppedItemType("content_block." + blockType)
			}
		}
		return nil, false
	}
	return projectClaudeStructured(pickClaudeFields([]byte(block.Raw), fields, "content."+blockType+".", audit), audit), true
}

func projectClaudeContent(content gjson.Result, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	out := []byte("[]")
	if !content.Exists() || !content.IsArray() {
		return out
	}
	for _, block := range content.Array() {
		projected, keep := projectClaudeBlock(block, audit)
		if !keep {
			continue
		}
		if next, err := sjson.SetRawBytes(out, "-1", projected); err == nil {
			out = next
		}
	}
	return out
}

func projectClaudeMessageObject(raw []byte, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	out := []byte("{}")
	msg := gjson.ParseBytes(raw)
	if !msg.IsObject() {
		return out
	}
	msg.ForEach(func(k, v gjson.Result) bool {
		key := k.String()
		if !claudeFieldAllowed(claudePublicMessageFields, key) {
			if audit != nil {
				audit.AddDroppedField(key)
			}
			return true
		}
		var projected []byte
		switch key {
		case "content":
			projected = projectClaudeContent(v, audit)
		case "usage":
			projected = projectClaudeUsage([]byte(v.Raw), audit)
			if projected == nil {
				return true
			}
		default:
			projected = []byte(v.Raw)
		}
		if next, err := sjson.SetRawBytes(out, key, projected); err == nil {
			out = next
		}
		return true
	})
	return projectClaudeStructured(out, audit)
}

// ProjectClaudeMessage rewrites a non-streaming /v1/messages body onto the
// public schema. Non-JSON input is returned unchanged; an error envelope is
// returned unchanged too, because neutralising errors is the handler's job and
// collapsing one into an empty message would hide the failure.
func ProjectClaudeMessage(payload []byte, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return payload
	}
	parsed := gjson.ParseBytes(payload)
	if !parsed.IsObject() {
		return payload
	}
	if strings.EqualFold(parsed.Get("type").String(), "error") || parsed.Get("error").IsObject() {
		return payload
	}
	return projectClaudeMessageObject(payload, audit)
}

// ProjectClaudeStreamFrame rewrites one SSE frame onto the public schema. The
// second return value is false when the frame carries nothing a client can use
// (an unknown event, or the remainder of a block that was dropped), in which
// case the caller must not forward it. plan may be nil for a one-off frame.
func ProjectClaudeStreamFrame(payload []byte, audit *relaycommon.ResponsesSanitizeAudit, plan *ClaudeStreamPlan) ([]byte, bool) {
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return payload, true
	}
	event := gjson.ParseBytes(payload)
	if !event.IsObject() {
		return payload, true
	}
	eventType := gjson.GetBytes(payload, "type").String()
	out := []byte("{}")
	set := func(key string, raw []byte) {
		if next, err := sjson.SetRawBytes(out, key, raw); err == nil {
			out = next
		}
	}
	index := gjson.GetBytes(payload, "index").Int()
	switch eventType {
	case "message_start":
		plan.reset()
		set("type", []byte(`"message_start"`))
		if msg := gjson.GetBytes(payload, "message"); msg.Exists() && msg.IsObject() {
			set("message", projectClaudeMessageObject([]byte(msg.Raw), audit))
		}
	case "content_block_start":
		set("type", []byte(`"content_block_start"`))
		set("index", []byte(gjson.GetBytes(payload, "index").Raw))
		block := gjson.GetBytes(payload, "content_block")
		projected, keep := projectClaudeBlock(block, audit)
		if !keep {
			plan.drop(index)
			return nil, false
		}
		set("content_block", projected)
	case "content_block_delta":
		if plan.droppedIndex(index) {
			return nil, false
		}
		set("type", []byte(`"content_block_delta"`))
		set("index", []byte(gjson.GetBytes(payload, "index").Raw))
		delta := gjson.GetBytes(payload, "delta")
		if delta.Exists() && delta.IsObject() {
			deltaType := gjson.GetBytes([]byte(delta.Raw), "type").String()
			fields, ok := claudePublicDeltaFields[deltaType]
			if !ok {
				if audit != nil {
					audit.AddDroppedItemType("delta." + deltaType)
				}
				return nil, false
			}
			set("delta", pickClaudeFields([]byte(delta.Raw), fields, "delta."+deltaType+".", audit))
		}
	case "content_block_stop":
		if plan.droppedIndex(index) {
			return nil, false
		}
		set("type", []byte(`"content_block_stop"`))
		set("index", []byte(gjson.GetBytes(payload, "index").Raw))
	case "message_delta":
		set("type", []byte(`"message_delta"`))
		if delta := gjson.GetBytes(payload, "delta"); delta.Exists() && delta.IsObject() {
			set("delta", pickClaudeFields([]byte(delta.Raw), claudePublicMessageDeltaFields, "delta.", audit))
		}
		if usage := gjson.GetBytes(payload, "usage"); usage.Exists() {
			if projected := projectClaudeUsage([]byte(usage.Raw), audit); projected != nil {
				set("usage", projected)
			}
		} else if audit != nil {
			audit.AddDroppedField("provider_usage")
		}
	case "message_stop", "ping":
		set("type", []byte(fmt.Sprintf("%q", eventType)))
	case "error":
		set("type", []byte(`"error"`))
		if errObj := gjson.GetBytes(payload, "error"); errObj.Exists() && errObj.IsObject() {
			set("error", pickClaudeFields([]byte(errObj.Raw), []string{"type", "message"}, "error.", audit))
		}
	default:
		if audit != nil {
			if eventType == "" {
				audit.AddDroppedFrame("untyped")
			} else {
				audit.AddDroppedFrame(eventType)
			}
		}
		return nil, false
	}
	return out, true
}

// claudeStreamPlanFor returns the per-attempt plan stored on the relay info,
// creating it on first use. A retry clears it (InitChannelMeta), so a fresh
// upstream response never inherits another attempt's dropped indexes.
func claudeStreamPlanFor(info *relaycommon.RelayInfo) *ClaudeStreamPlan {
	if info == nil {
		return NewClaudeStreamPlan()
	}
	if plan, ok := info.ClaudeSanitizeStreamState.(*ClaudeStreamPlan); ok && plan != nil {
		return plan
	}
	plan := NewClaudeStreamPlan()
	info.ClaudeSanitizeStreamState = plan
	return plan
}
