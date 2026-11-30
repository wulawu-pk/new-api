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
// Fixed protocol envelopes are filtered down to their documented members.
// Text, encrypted payloads, signatures and customer-owned JSON remain raw.

import (
	"slices"
	"strconv"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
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
	"usage",
}

var claudePublicContainerFields = []string{"id", "expires_at", "skills"}

// claudeThinkingBindingBeta is the beta the reference ties input_transformations
// to: a client asks for the thinking-binding controls and expects to be told
// which blocks were dropped or kept for it. A client that did not ask for the
// beta gets a stable-shaped message, so the member stays out of its copy.
const claudeThinkingBindingBeta = "thinking-binding-controls-2026-08-01"

var claudePublicInputTransformationFields = []string{"path", "reason", "type"}

// ClaudeProjectOptions carries the request-level facts that decide whether a
// beta-only response member may travel back to this particular client.
type ClaudeProjectOptions struct {
	// ThinkingBinding is set when the client sent the thinking-binding beta.
	ThinkingBinding bool
}

// ClaudeProjectOptionsFromBetas reads the client's anthropic-beta header values,
// which may arrive as several header lines or one comma-separated line.
func ClaudeProjectOptionsFromBetas(betas []string) ClaudeProjectOptions {
	for _, line := range betas {
		for _, beta := range strings.Split(line, ",") {
			if strings.TrimSpace(beta) == claudeThinkingBindingBeta {
				return ClaudeProjectOptions{ThinkingBinding: true}
			}
		}
	}
	return ClaudeProjectOptions{}
}

var claudePublicContainerSkillFields = []string{"type", "skill_id", "version"}

var claudePublicStopDetailsFields = []string{"type", "category", "explanation"}

var claudePublicCallerFields = map[string][]string{
	"direct":                  {"type"},
	"code_execution_20250825": {"type", "tool_id"},
	"code_execution_20260120": {"type", "tool_id"},
}

var claudeCacheMissFields = map[string][]string{
	"model_changed":              {"type", "cache_missed_input_tokens"},
	"system_changed":             {"type", "cache_missed_input_tokens"},
	"tools_changed":              {"type", "cache_missed_input_tokens"},
	"messages_changed":           {"type", "cache_missed_input_tokens"},
	"previous_message_not_found": {"type"},
	"unavailable":                {"type"},
}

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
	"compaction":                             {"type", "content", "encrypted_content", "signature", "tool_changes"},
	"fallback":                               {"type", "from", "to", "trigger"},
	"mcp_tool_listing":                       {"type", "mcp_server_name", "tools"},
	"advisor_tool_result":                    {"type", "tool_use_id", "content"},
	"container_upload":                       {"type", "file_id"},
}

var claudePublicDeltaFields = map[string][]string{
	"text_delta":       {"type", "text"},
	"compaction_delta": {"type", "content", "encrypted_content"},
	"thinking_delta":   {"type", "thinking", "estimated_tokens"},
	"signature_delta":  {"type", "signature"},
	"input_json_delta": {"type", "partial_json"},
	"citations_delta":  {"type", "citation"},
}

var claudePublicCitationFields = map[string][]string{
	"char_location":              {"type", "cited_text", "document_index", "document_title", "file_id", "start_char_index", "end_char_index"},
	"page_location":              {"type", "cited_text", "document_index", "document_title", "file_id", "start_page_number", "end_page_number"},
	"content_block_location":     {"type", "cited_text", "document_index", "document_title", "file_id", "start_block_index", "end_block_index"},
	"web_search_result_location": {"type", "cited_text", "encrypted_index", "title", "url"},
	"search_result_location":     {"type", "cited_text", "search_result_index", "source", "title", "start_block_index", "end_block_index"},
}

var claudePublicResultFields = map[string]map[string][]string{
	"web_search_tool_result": {
		"web_search_result":            {"type", "url", "title", "page_age", "encrypted_content"},
		"web_search_tool_result_error": {"type", "error_code"},
	},
	"web_fetch_tool_result": {
		"web_fetch_result":            {"type", "url", "retrieved_at", "content"},
		"web_fetch_tool_result_error": {"type", "error_code"},
	},
	"code_execution_tool_result": {
		"code_execution_result":            {"type", "return_code", "stdout", "stderr", "content"},
		"encrypted_code_execution_result":  {"type", "return_code", "encrypted_stdout", "stderr", "content"},
		"code_execution_tool_result_error": {"type", "error_code"},
	},
	"bash_code_execution_tool_result": {
		"bash_code_execution_result":            {"type", "return_code", "stdout", "stderr", "content"},
		"bash_code_execution_tool_result_error": {"type", "error_code"},
	},
	"text_editor_code_execution_tool_result": {
		"text_editor_code_execution_view_result":        {"type", "content", "file_type", "num_lines", "start_line", "total_lines"},
		"text_editor_code_execution_create_result":      {"type", "is_file_update"},
		"text_editor_code_execution_str_replace_result": {"type", "lines", "new_lines", "new_start", "old_lines", "old_start"},
		"text_editor_code_execution_tool_result_error":  {"type", "error_code", "error_message"},
	},
	"tool_search_tool_result": {
		"tool_search_tool_search_result": {"type", "tool_references"},
		"tool_search_tool_result_error":  {"type", "error_code", "error_message"},
	},
	"mcp_tool_result": {"text": {"type", "text", "citations"}},
}

var claudePublicMessageDeltaFields = []string{
	"stop_reason",
	"stop_sequence",
	"stop_details",
	"container",
}

// ClaudeStreamPlan maps open upstream blocks to the indexes actually emitted.
// Closed (or suppressed) blocks cannot receive deltas; index reuse opens a new block.
type ClaudeStreamPlan struct {
	active map[int64]claudeOpenBlock
	next   int64
}

type claudeOpenBlock struct {
	index int64
	kind  string
}

func NewClaudeStreamPlan() *ClaudeStreamPlan { return &ClaudeStreamPlan{} }

var claudeDeltaBlockTypes = map[string][]string{
	"text_delta":       {"text"},
	"citations_delta":  {"text"},
	"signature_delta":  {"thinking", "compaction"},
	"thinking_delta":   {"thinking"},
	"input_json_delta": {"tool_use", "server_tool_use", "mcp_tool_use"},
	"compaction_delta": {"compaction"},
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
	// Avoid re-encoding clean objects (notably caller). Duplicate keys cannot
	// take this fast path: a second copy could bypass nested projection.
	seen := make(map[string]struct{}, len(fields))
	clean := true
	obj.ForEach(func(k, v gjson.Result) bool {
		key := k.String()
		_, duplicate := seen[key]
		clean = !duplicate && slices.Contains(fields, key)
		if clean {
			seen[key] = struct{}{}
		}
		return clean
	})
	if clean {
		return src
	}
	obj.ForEach(func(k, v gjson.Result) bool {
		key := k.String()
		if !slices.Contains(fields, key) {
			audit.AddDroppedField(where + key)
			return true
		}
		out, _ = sjson.SetRawBytes(out, key, []byte(v.Raw))
		return true
	})
	return out
}

// projectClaudeChild narrows a fixed-shape object or array of objects.
// Null is preserved; other unexpected shapes cannot carry public members.
func projectClaudeChild(obj []byte, key, where string, fields []string, array bool, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	child := gjson.GetBytes(obj, key)
	if !child.Exists() || child.Type == gjson.Null {
		return obj
	}
	var raw []byte
	switch {
	case array && child.IsArray():
		raw = []byte("[]")
		for _, entry := range child.Array() {
			if !entry.IsObject() {
				audit.AddDroppedItemType(where + ".not-an-object")
				continue
			}
			raw, _ = sjson.SetRawBytes(raw, "-1", pickClaudeFields([]byte(entry.Raw), fields, where+".", audit))
		}
	case !array && child.IsObject():
		raw = pickClaudeFields([]byte(child.Raw), fields, where+".", audit)
	default:
		audit.AddDroppedField(where)
		out, _ := sjson.DeleteBytes(obj, key)
		return out
	}
	out, _ := sjson.SetRawBytes(obj, key, raw)
	return out
}

// projectClaudeTypedChild filters a discriminated protocol union while
// retaining the original bytes when every member already matches its variant.
func projectClaudeTypedChild(obj []byte, key, where string, variants map[string][]string, array bool, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	child := gjson.GetBytes(obj, key)
	if !child.Exists() || child.Type == gjson.Null {
		return obj
	}
	entries := []gjson.Result{child}
	if array && child.IsArray() {
		entries = child.Array()
	} else if array || !child.IsObject() {
		audit.AddDroppedField(where)
		out, _ := sjson.DeleteBytes(obj, key)
		return out
	}
	raw := []byte("[]")
	changed := false
	for _, entry := range entries {
		kind := entry.Get("type").String()
		fields, known := variants[kind]
		if !entry.IsObject() || !known {
			audit.AddDroppedItemType(where + "." + kind)
			changed = true
			continue
		}
		projected := pickClaudeFields([]byte(entry.Raw), fields, where+".", audit)
		if kind == "text" {
			projected = projectClaudeTypedChild(projected, "citations", where+".citations", claudePublicCitationFields, true, audit)
		}
		changed = changed || string(projected) != entry.Raw
		if array {
			raw, _ = sjson.SetRawBytes(raw, "-1", projected)
		} else {
			raw = projected
		}
	}
	if !changed {
		return obj
	}
	if !array && string(raw) == "[]" {
		out, _ := sjson.DeleteBytes(obj, key)
		return out
	}
	out, _ := sjson.SetRawBytes(obj, key, raw)
	return out
}

func projectClaudeStructured(obj []byte, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	callerType := gjson.GetBytes(obj, "caller.type").String()
	obj = projectClaudeChild(obj, "caller", "caller", claudePublicCallerFields[callerType], false, audit)
	obj = projectClaudeChild(obj, "diagnostics", "diagnostics", []string{"cache_miss_reason"}, false, audit)
	reasonType := gjson.GetBytes(obj, "diagnostics.cache_miss_reason.type").String()
	obj = projectClaudeChild(obj, "diagnostics.cache_miss_reason", "diagnostics.cache_miss_reason", claudeCacheMissFields[reasonType], false, audit)
	obj = projectClaudeChild(obj, "stop_details", "stop_details", claudePublicStopDetailsFields, false, audit)
	obj = projectClaudeChild(obj, "container", "container", claudePublicContainerFields, false, audit)
	return projectClaudeChild(obj, "container.skills", "container.skills", claudePublicContainerSkillFields, true, audit)
}

func projectClaudeUsage(raw []byte, delta bool, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	usage := gjson.ParseBytes(raw)
	if !usage.IsObject() {
		return nil
	}
	return helper.RebuildClaudeUsage(usage, delta, audit.AddDroppedField)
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
	out := projectClaudeStructured(pickClaudeFields([]byte(block.Raw), fields, "content."+blockType+".", audit), audit)
	if variants, ok := claudePublicResultFields[blockType]; ok {
		content := gjson.GetBytes(out, "content")
		// MCP may return a plain string as well as an array of text blocks.
		if blockType != "mcp_tool_result" || content.Type != gjson.String {
			array := blockType == "mcp_tool_result" || blockType == "web_search_tool_result" && content.IsArray()
			out = projectClaudeTypedChild(out, "content", blockType+".content", variants, array, audit)
		}
		switch gjson.GetBytes(out, "content.type").String() {
		case "web_fetch_result":
			out = projectClaudeTypedChild(out, "content.content", "web_fetch_result.content", map[string][]string{"document": {"type", "title", "citations", "source"}}, false, audit)
			out = projectClaudeChild(out, "content.content.citations", "web_fetch_result.content.citations", []string{"enabled"}, false, audit)
			out = projectClaudeTypedChild(out, "content.content.source", "web_fetch_result.content.source", map[string][]string{"text": {"type", "media_type", "data"}, "base64": {"type", "media_type", "data"}}, false, audit)
		case "code_execution_result", "encrypted_code_execution_result":
			out = projectClaudeTypedChild(out, "content.content", "code_execution_result.content", map[string][]string{"code_execution_output": {"type", "file_id"}}, true, audit)
		case "bash_code_execution_result":
			out = projectClaudeTypedChild(out, "content.content", "bash_code_execution_result.content", map[string][]string{"bash_code_execution_output": {"type", "file_id"}}, true, audit)
		case "tool_search_tool_search_result":
			out = projectClaudeTypedChild(out, "content.tool_references", "tool_search_tool_search_result.tool_references", map[string][]string{"tool_reference": {"type", "tool_name"}}, true, audit)
		}
	}
	switch blockType {
	case "text":
		out = projectClaudeTypedChild(out, "citations", "text.citations", claudePublicCitationFields, true, audit)
	case "fallback":
		for _, key := range []string{"from", "to"} {
			out = projectClaudeChild(out, key, "fallback."+key, []string{"model"}, false, audit)
		}
		out = projectClaudeChild(out, "trigger", "fallback.trigger", []string{"type", "category"}, false, audit)
	case "mcp_tool_listing":
		out = projectClaudeChild(out, "tools", "mcp_tool_listing.tools", []string{"input_schema", "name", "description"}, true, audit)
	case "advisor_tool_result":
		var fields []string
		switch block.Get("content.type").String() {
		case "advisor_result":
			fields = []string{"type", "text", "stop_reason"}
		case "advisor_redacted_result":
			fields = []string{"type", "encrypted_content", "stop_reason"}
		case "advisor_tool_result_error":
			fields = []string{"type", "error_code"}
		default:
			audit.AddDroppedItemType("advisor_tool_result.unrecognized_content")
			return nil, false
		}
		out = projectClaudeChild(out, "content", "advisor_tool_result.content", fields, false, audit)
	}
	return out, true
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

func projectClaudeMessageObject(raw []byte, opts ClaudeProjectOptions, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	out := []byte("{}")
	msg := gjson.ParseBytes(raw)
	if !msg.IsObject() {
		return out
	}
	msg.ForEach(func(k, v gjson.Result) bool {
		key := k.String()
		if !slices.Contains(claudePublicMessageFields, key) && key != "input_transformations" {
			if audit != nil {
				audit.AddDroppedField(key)
			}
			return true
		}
		var projected []byte
		switch key {
		case "input_transformations":
			if !opts.ThinkingBinding {
				if audit != nil {
					audit.AddDroppedField(key)
				}
				return true
			}
			wrapped := projectClaudeTypedChild([]byte(`{"input_transformations":`+v.Raw+`}`), "input_transformations",
				"input_transformations", map[string][]string{
					"thinking_dropped":          claudePublicInputTransformationFields,
					"thinking_mismatch_allowed": claudePublicInputTransformationFields,
				}, true, audit)
			kept := gjson.GetBytes(wrapped, "input_transformations")
			if !kept.Exists() {
				if audit != nil {
					audit.AddDroppedField(key)
				}
				return true
			}
			projected = []byte(kept.Raw)
		case "content":
			projected = projectClaudeContent(v, audit)
		case "usage":
			projected = projectClaudeUsage([]byte(v.Raw), false, audit)
			if projected == nil {
				audit.AddDroppedField(key)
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

// isClaudeErrorPayload is shared with the transport handler so an unclassified
// error member in a successful response cannot bypass public projection.
func isClaudeErrorPayload(payload []byte) bool {
	parsed := gjson.ParseBytes(payload)
	return strings.EqualFold(parsed.Get("type").String(), "error") || parsed.Get("error.type").String() != ""
}

// ProjectClaudeMessage projects both successful messages and error envelopes.
// Transport handlers neutralize errors before this customer-byte boundary.
func ProjectClaudeMessage(payload []byte, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	return ProjectClaudeMessageFor(payload, ClaudeProjectOptions{}, audit)
}

// ProjectClaudeMessageFor is ProjectClaudeMessage with the request-level beta
// facts that decide which beta-only members this client may see.
func ProjectClaudeMessageFor(payload []byte, opts ClaudeProjectOptions, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return payload
	}
	parsed := gjson.ParseBytes(payload)
	if !parsed.IsObject() {
		return payload
	}
	if isClaudeErrorPayload(payload) {
		out := pickClaudeFields(payload, []string{"type", "error"}, "", audit)
		return projectClaudeChild(out, "error", "error", []string{"type", "message"}, false, audit)
	}
	return projectClaudeMessageObject(payload, opts, audit)
}

// ProjectClaudeStreamFrame rewrites one SSE frame onto the public schema. The
// second return value is false when the frame carries nothing a client can use
// (an unknown event, or the remainder of a block that was dropped), in which
// case the caller must not forward it. plan may be nil for a one-off frame.
func ProjectClaudeStreamFrame(payload []byte, opts ClaudeProjectOptions, audit *relaycommon.ResponsesSanitizeAudit, plan *ClaudeStreamPlan) ([]byte, bool) {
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
	var index int64
	if eventType == "content_block_start" || eventType == "content_block_delta" || eventType == "content_block_stop" {
		value := event.Get("index")
		var err error
		index, err = strconv.ParseInt(value.Raw, 10, 64)
		if value.Type != gjson.Number || err != nil || index < 0 {
			audit.AddDroppedFrame(eventType)
			return nil, false
		}
	}
	set("type", []byte(event.Get("type").Raw))
	switch eventType {
	case "message_start":
		if plan != nil {
			*plan = ClaudeStreamPlan{}
		}
		if msg := event.Get("message"); msg.IsObject() {
			projected := projectClaudeMessageObject([]byte(msg.Raw), opts, audit)
			set("message", projected)
			if plan != nil {
				// Initial content is already materialized, not an open streamed block.
				plan.next = gjson.GetBytes(projected, "content.#").Int()
			}
		}
	case "content_block_start":
		block := event.Get("content_block")
		projected, keep := projectClaudeBlock(block, audit)
		if !keep {
			// A private replacement must never route deltas into the previous public block.
			if plan != nil {
				delete(plan.active, index)
			}
			audit.AddDroppedFrame(eventType)
			return nil, false
		}
		public := index
		if plan != nil {
			// First accepted start owns this index until its stop.
			if _, duplicate := plan.active[index]; duplicate {
				audit.AddDroppedFrame(eventType)
				return nil, false
			}
			if plan.active == nil {
				plan.active = make(map[int64]claudeOpenBlock)
			}
			public = plan.next
			plan.next++
			plan.active[index] = claudeOpenBlock{index: public, kind: block.Get("type").String()}
		}
		set("index", strconv.AppendInt(nil, public, 10))
		set("content_block", projected)
	case "content_block_delta", "content_block_stop":
		public := index
		var block claudeOpenBlock
		if plan != nil {
			var found bool
			block, found = plan.active[index]
			if !found {
				audit.AddDroppedFrame(eventType)
				return nil, false
			}
			public = block.index
		}
		if eventType == "content_block_stop" {
			if plan != nil {
				delete(plan.active, index)
			}
		} else {
			delta := event.Get("delta")
			kind := delta.Get("type").String()
			fields, ok := claudePublicDeltaFields[kind]
			if !ok || plan != nil && !slices.Contains(claudeDeltaBlockTypes[kind], block.kind) {
				if kind == "" {
					kind = "untyped"
				}
				audit.AddDroppedItemType("delta." + kind)
				audit.AddDroppedFrame(eventType)
				return nil, false
			}
			projected := pickClaudeFields([]byte(delta.Raw), fields, "delta."+kind+".", audit)
			if kind == "citations_delta" {
				projected = projectClaudeTypedChild(projected, "citation", "delta.citation", claudePublicCitationFields, false, audit)
			}
			set("delta", projected)
		}
		set("index", strconv.AppendInt(nil, public, 10))
	case "message_delta":
		if delta := gjson.GetBytes(payload, "delta"); delta.Exists() && delta.IsObject() {
			set("delta", projectClaudeStructured(pickClaudeFields([]byte(delta.Raw), claudePublicMessageDeltaFields, "delta.", audit), audit))
		}
		if usage := gjson.GetBytes(payload, "usage"); usage.Exists() {
			if projected := projectClaudeUsage([]byte(usage.Raw), true, audit); projected != nil {
				set("usage", projected)
			}
		}
	case "message_stop":
		if plan != nil {
			*plan = ClaudeStreamPlan{}
		}
	case "ping":
	case "error":
		if plan != nil {
			*plan = ClaudeStreamPlan{}
		}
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
	// Compare literal keys: extensions may contain JSON-path syntax.
	if audit != nil {
		keys := gjson.ParseBytes(out).Map()
		event.ForEach(func(k, v gjson.Result) bool {
			if _, kept := keys[k.String()]; !kept {
				audit.AddDroppedField(k.String())
			}
			return true
		})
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
