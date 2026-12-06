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
	"bytes"
	"slices"
	"strconv"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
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

// Precompiled bitmask field sets for O(1), zero-allocation allow-list checks.
type claudeFieldSet map[string]uint64

func makeClaudeFieldSet(fields []string) claudeFieldSet {
	if len(fields) == 0 {
		return nil
	}
	m := make(claudeFieldSet, len(fields))
	for i, f := range fields {
		m[f] = 1 << i
	}
	return m
}

func makeClaudeVariantSets(src map[string][]string) map[string]claudeFieldSet {
	out := make(map[string]claudeFieldSet, len(src))
	for k, v := range src {
		out[k] = makeClaudeFieldSet(v)
	}
	return out
}

var (
	fsMessage               = makeClaudeFieldSet(claudePublicMessageFields)
	fsContainer             = makeClaudeFieldSet(claudePublicContainerFields)
	fsContainerSkill        = makeClaudeFieldSet(claudePublicContainerSkillFields)
	fsStopDetails           = makeClaudeFieldSet(claudePublicStopDetailsFields)
	fsDiagnostics           = makeClaudeFieldSet([]string{"cache_miss_reason"})
	fsMessageDelta          = makeClaudeFieldSet(claudePublicMessageDeltaFields)
	fsErrorEnvelope         = makeClaudeFieldSet([]string{"type", "error"})
	fsErrorBody             = makeClaudeFieldSet([]string{"type", "message"})
	fsFallbackEndpoint      = makeClaudeFieldSet([]string{"model"})
	fsFallbackTrigger       = makeClaudeFieldSet([]string{"type", "category"})
	fsMCPToolListingTool    = makeClaudeFieldSet([]string{"input_schema", "name", "description"})
	fsAdvisorResult         = makeClaudeFieldSet([]string{"type", "text", "stop_reason"})
	fsAdvisorRedacted       = makeClaudeFieldSet([]string{"type", "encrypted_content", "stop_reason"})
	fsAdvisorError          = makeClaudeFieldSet([]string{"type", "error_code"})
	fsWebFetchCitations     = makeClaudeFieldSet([]string{"enabled"})
	fsCallerVariants        = makeClaudeVariantSets(claudePublicCallerFields)
	fsCacheMissVariants     = makeClaudeVariantSets(claudeCacheMissFields)
	fsBlockVariants         = makeClaudeVariantSets(claudePublicBlockFields)
	fsDeltaVariants         = makeClaudeVariantSets(claudePublicDeltaFields)
	fsCitationVariants      = makeClaudeVariantSets(claudePublicCitationFields)
	fsInputTransformVariant = makeClaudeVariantSets(map[string][]string{
		"thinking_dropped":          claudePublicInputTransformationFields,
		"thinking_mismatch_allowed": claudePublicInputTransformationFields,
	})
	fsWebFetchDocument = makeClaudeVariantSets(map[string][]string{
		"document": {"type", "title", "citations", "source"},
	})
	fsWebFetchSource = makeClaudeVariantSets(map[string][]string{
		"text":   {"type", "media_type", "data"},
		"base64": {"type", "media_type", "data"},
	})
	fsCodeExecOutput = makeClaudeVariantSets(map[string][]string{
		"code_execution_output": {"type", "file_id"},
	})
	fsBashExecOutput = makeClaudeVariantSets(map[string][]string{
		"bash_code_execution_output": {"type", "file_id"},
	})
	fsToolSearchRef = makeClaudeVariantSets(map[string][]string{
		"tool_reference": {"type", "tool_name"},
	})
	fsResultVariants = func() map[string]map[string]claudeFieldSet {
		out := make(map[string]map[string]claudeFieldSet, len(claudePublicResultFields))
		for k, v := range claudePublicResultFields {
			out[k] = makeClaudeVariantSets(v)
		}
		return out
	}()
)

type claudeSpan struct {
	kStart, kEnd int
	vStart, vEnd int
	kEsc         bool
	bit          uint64
}

func claudeExtractTypeField(b []byte, objStart int) string {
	if objStart >= len(b) || b[objStart] != '{' {
		return ""
	}
	var out string
	_, _ = helper.JSONObjectEach(b, objStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if !helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "type") {
			return true
		}
		switch b[vStart] {
		case '"':
			hasEsc := bytes.IndexByte(b[vStart+1:vEnd-1], '\\') >= 0
			out = helper.JSONStringValue(b, vStart, vEnd, hasEsc)
		case 'n':
			out = ""
		default:
			out = helper.BytesToStringRO(b[vStart:vEnd])
		}
		return false
	})
	return out
}

func claudeCollectMembers(b []byte, objStart int, fs claudeFieldSet, where string, audit *relaycommon.ResponsesSanitizeAudit, dst []claudeSpan) ([]claudeSpan, bool) {
	dst = dst[:0]
	var seen uint64
	clean := true
	p := helper.SkipJSONWS(b, objStart+1)
	if p >= len(b) || b[p] == '}' {
		return dst, true
	}
	for {
		kStart := p
		kEnd, kEsc := helper.ScanJSONStringEnd(b, p)
		p = helper.SkipJSONWS(b, kEnd)
		vStart := helper.SkipJSONWS(b, p+1)
		vEnd := helper.SkipJSONValue(b, vStart)
		key := helper.JSONStringValue(b, kStart, kEnd, kEsc)
		bit := fs[key]
		if bit == 0 {
			clean = false
			if audit != nil {
				audit.AddDroppedField(where + key)
			}
		} else if seen&bit != 0 {
			clean = false
			for i := range dst {
				if dst[i].bit == bit {
					dst[i] = claudeSpan{kStart: kStart, kEnd: kEnd, vStart: vStart, vEnd: vEnd, kEsc: kEsc, bit: bit}
					break
				}
			}
		} else {
			seen |= bit
			dst = append(dst, claudeSpan{kStart: kStart, kEnd: kEnd, vStart: vStart, vEnd: vEnd, kEsc: kEsc, bit: bit})
		}
		p = helper.SkipJSONWS(b, vEnd)
		if b[p] == ',' {
			p = helper.SkipJSONWS(b, p+1)
			continue
		}
		break
	}
	return dst, clean
}

func claudeAppendPickedObject(dst, b []byte, objStart, objEnd int, fs claudeFieldSet, where string, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	if objStart >= len(b) || b[objStart] != '{' {
		if audit != nil && objEnd > objStart {
			audit.AddDroppedItemType(where + "not-an-object")
		}
		return append(dst, "{}"...)
	}
	var spanBuf [16]claudeSpan
	spans, clean := claudeCollectMembers(b, objStart, fs, where, audit, spanBuf[:0])
	if clean {
		return append(dst, b[objStart:objEnd]...)
	}
	dst = append(dst, '{')
	for i, s := range spans {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		dst = append(dst, b[s.vStart:s.vEnd]...)
	}
	return append(dst, '}')
}

func claudeAppendChildValue(dst, b []byte, vStart, vEnd int, where string, fs claudeFieldSet, array bool, audit *relaycommon.ResponsesSanitizeAudit) ([]byte, bool) {
	if helper.IsJSONNull(b, vStart, vEnd) {
		return append(dst, "null"...), true
	}
	c := b[vStart]
	if array && c == '[' {
		dst = append(dst, '[')
		first := true
		_, _ = helper.JSONArrayEach(b, vStart, func(_ int, eStart, eEnd int) bool {
			if b[eStart] != '{' {
				if audit != nil {
					audit.AddDroppedItemType(where + ".not-an-object")
				}
				return true
			}
			if !first {
				dst = append(dst, ',')
			}
			first = false
			dst = claudeAppendPickedObject(dst, b, eStart, eEnd, fs, where+".", audit)
			return true
		})
		return append(dst, ']'), true
	}
	if !array && c == '{' {
		return claudeAppendPickedObject(dst, b, vStart, vEnd, fs, where+".", audit), true
	}
	if audit != nil {
		audit.AddDroppedField(where)
	}
	return dst, false
}

func claudeAppendTypedValue(dst, b []byte, vStart, vEnd int, where string, variants map[string]claudeFieldSet, array bool, audit *relaycommon.ResponsesSanitizeAudit) ([]byte, bool) {
	if helper.IsJSONNull(b, vStart, vEnd) {
		return append(dst, "null"...), true
	}
	c := b[vStart]
	if array {
		if c != '[' {
			if audit != nil {
				audit.AddDroppedField(where)
			}
			return dst, false
		}
		dst = append(dst, '[')
		first := true
		_, _ = helper.JSONArrayEach(b, vStart, func(_ int, eStart, eEnd int) bool {
			if b[eStart] != '{' {
				if audit != nil {
					audit.AddDroppedItemType(where + ".")
				}
				return true
			}
			kind := claudeExtractTypeField(b, eStart)
			fs, known := variants[kind]
			if !known {
				if audit != nil {
					audit.AddDroppedItemType(where + "." + kind)
				}
				return true
			}
			if !first {
				dst = append(dst, ',')
			}
			first = false
			dst = claudeAppendTypedEntry(dst, b, eStart, eEnd, where, kind, fs, audit)
			return true
		})
		return append(dst, ']'), true
	}
	if c != '{' {
		if audit != nil {
			audit.AddDroppedField(where)
		}
		return dst, false
	}
	kind := claudeExtractTypeField(b, vStart)
	fs, known := variants[kind]
	if !known {
		if audit != nil {
			audit.AddDroppedItemType(where + "." + kind)
		}
		return dst, false
	}
	return claudeAppendTypedEntry(dst, b, vStart, vEnd, where, kind, fs, audit), true
}

func claudeAppendTypedEntry(dst, b []byte, eStart, eEnd int, where, kind string, fs claudeFieldSet, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	if kind != "text" {
		return claudeAppendPickedObject(dst, b, eStart, eEnd, fs, where+".", audit)
	}
	var spanBuf [8]claudeSpan
	spans, clean := claudeCollectMembers(b, eStart, fs, where+".", audit, spanBuf[:0])
	hasCitations := false
	for _, s := range spans {
		if helper.JSONKeyEquals(b, s.kStart, s.kEnd, s.kEsc, "citations") {
			hasCitations = true
			break
		}
	}
	if clean && !hasCitations {
		return append(dst, b[eStart:eEnd]...)
	}
	objMark := len(dst)
	dst = append(dst, '{')
	first := true
	changed := !clean
	for _, s := range spans {
		mark := len(dst)
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		if helper.JSONKeyEquals(b, s.kStart, s.kEnd, s.kEsc, "citations") {
			valMark := len(dst)
			var keep bool
			dst, keep = claudeAppendTypedValue(dst, b, s.vStart, s.vEnd, where+".citations", fsCitationVariants, true, audit)
			if !keep {
				changed = true
				dst = dst[:mark]
				continue
			}
			if !changed && !bytes.Equal(dst[valMark:], b[s.vStart:s.vEnd]) {
				changed = true
			}
		} else {
			dst = append(dst, b[s.vStart:s.vEnd]...)
		}
		first = false
	}
	if !changed {
		return append(dst[:objMark], b[eStart:eEnd]...)
	}
	return append(dst, '}')
}

func claudeAppendStructuredValue(dst, b []byte, key string, vStart, vEnd int, audit *relaycommon.ResponsesSanitizeAudit) ([]byte, bool, bool) {
	switch key {
	case "caller":
		if helper.IsJSONNull(b, vStart, vEnd) {
			return append(dst, "null"...), true, true
		}
		if b[vStart] != '{' {
			if audit != nil {
				audit.AddDroppedField("caller")
			}
			return dst, false, true
		}
		callerType := claudeExtractTypeField(b, vStart)
		return claudeAppendPickedObject(dst, b, vStart, vEnd, fsCallerVariants[callerType], "caller.", audit), true, true
	case "diagnostics":
		if helper.IsJSONNull(b, vStart, vEnd) {
			return append(dst, "null"...), true, true
		}
		if b[vStart] != '{' {
			if audit != nil {
				audit.AddDroppedField("diagnostics")
			}
			return dst, false, true
		}
		return claudeAppendDiagnostics(dst, b, vStart, vEnd, audit), true, true
	case "stop_details":
		out, keep := claudeAppendChildValue(dst, b, vStart, vEnd, "stop_details", fsStopDetails, false, audit)
		return out, keep, true
	case "container":
		if helper.IsJSONNull(b, vStart, vEnd) {
			return append(dst, "null"...), true, true
		}
		if b[vStart] != '{' {
			if audit != nil {
				audit.AddDroppedField("container")
			}
			return dst, false, true
		}
		return claudeAppendContainer(dst, b, vStart, vEnd, audit), true, true
	}
	return dst, true, false
}

func claudeAppendDiagnostics(dst, b []byte, objStart, objEnd int, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	var spanBuf [4]claudeSpan
	spans, _ := claudeCollectMembers(b, objStart, fsDiagnostics, "diagnostics.", audit, spanBuf[:0])
	dst = append(dst, '{')
	first := true
	for _, s := range spans {
		mark := len(dst)
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		if helper.IsJSONNull(b, s.vStart, s.vEnd) {
			dst = append(dst, "null"...)
		} else if b[s.vStart] == '{' {
			reasonType := claudeExtractTypeField(b, s.vStart)
			dst = claudeAppendPickedObject(dst, b, s.vStart, s.vEnd, fsCacheMissVariants[reasonType], "diagnostics.cache_miss_reason.", audit)
		} else {
			if audit != nil {
				audit.AddDroppedField("diagnostics.cache_miss_reason")
			}
			dst = dst[:mark]
			continue
		}
		first = false
	}
	return append(dst, '}')
}

func claudeAppendContainer(dst, b []byte, objStart, objEnd int, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	var spanBuf [4]claudeSpan
	spans, _ := claudeCollectMembers(b, objStart, fsContainer, "container.", audit, spanBuf[:0])
	dst = append(dst, '{')
	first := true
	for _, s := range spans {
		mark := len(dst)
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		if helper.JSONKeyEquals(b, s.kStart, s.kEnd, s.kEsc, "skills") {
			var keep bool
			dst, keep = claudeAppendChildValue(dst, b, s.vStart, s.vEnd, "container.skills", fsContainerSkill, true, audit)
			if !keep {
				dst = dst[:mark]
				continue
			}
		} else {
			dst = append(dst, b[s.vStart:s.vEnd]...)
		}
		first = false
	}
	return append(dst, '}')
}

func claudeAppendWebFetchDocument(dst, b []byte, objStart, objEnd int, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	var spanBuf [8]claudeSpan
	spans, clean := claudeCollectMembers(b, objStart, fsWebFetchDocument["document"], "web_fetch_result.content.", audit, spanBuf[:0])
	objMark := len(dst)
	dst = append(dst, '{')
	first := true
	changed := !clean
	for _, s := range spans {
		mark := len(dst)
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		key := helper.JSONStringValue(b, s.kStart, s.kEnd, s.kEsc)
		switch key {
		case "citations":
			valMark := len(dst)
			var keep bool
			dst, keep = claudeAppendChildValue(dst, b, s.vStart, s.vEnd, "web_fetch_result.content.citations", fsWebFetchCitations, false, audit)
			if !keep {
				changed = true
				dst = dst[:mark]
				continue
			}
			if !changed && !bytes.Equal(dst[valMark:], b[s.vStart:s.vEnd]) {
				changed = true
			}
		case "source":
			valMark := len(dst)
			var keep bool
			dst, keep = claudeAppendTypedValue(dst, b, s.vStart, s.vEnd, "web_fetch_result.content.source", fsWebFetchSource, false, audit)
			if !keep {
				changed = true
				dst = dst[:mark]
				continue
			}
			if !changed && !bytes.Equal(dst[valMark:], b[s.vStart:s.vEnd]) {
				changed = true
			}
		default:
			dst = append(dst, b[s.vStart:s.vEnd]...)
		}
		first = false
	}
	if !changed {
		return append(dst[:objMark], b[objStart:objEnd]...)
	}
	return append(dst, '}')
}

func claudeAppendResultContent(dst, b []byte, blockType string, vStart, vEnd int, audit *relaycommon.ResponsesSanitizeAudit) ([]byte, bool) {
	if helper.IsJSONNull(b, vStart, vEnd) {
		return append(dst, "null"...), true
	}
	if blockType == "mcp_tool_result" && b[vStart] == '"' {
		return append(dst, b[vStart:vEnd]...), true
	}
	variants := fsResultVariants[blockType]
	array := blockType == "mcp_tool_result" || (blockType == "web_search_tool_result" && b[vStart] == '[')
	if array {
		return claudeAppendTypedValue(dst, b, vStart, vEnd, blockType+".content", variants, true, audit)
	}
	if b[vStart] != '{' {
		if audit != nil {
			audit.AddDroppedField(blockType + ".content")
		}
		return dst, false
	}
	contentType := claudeExtractTypeField(b, vStart)
	fs, known := variants[contentType]
	if !known {
		if audit != nil {
			audit.AddDroppedItemType(blockType + ".content." + contentType)
		}
		return dst, false
	}
	switch contentType {
	case "web_fetch_result", "code_execution_result", "encrypted_code_execution_result", "bash_code_execution_result", "tool_search_tool_search_result":
		var spanBuf [8]claudeSpan
		spans, clean := claudeCollectMembers(b, vStart, fs, blockType+".content.", audit, spanBuf[:0])
		objMark := len(dst)
		dst = append(dst, '{')
		first := true
		changed := !clean
		for _, s := range spans {
			mark := len(dst)
			if !first {
				dst = append(dst, ',')
			}
			dst = append(dst, b[s.kStart:s.kEnd]...)
			dst = append(dst, ':')
			key := helper.JSONStringValue(b, s.kStart, s.kEnd, s.kEsc)
			keep := true
			valMark := len(dst)
			switch {
			case contentType == "web_fetch_result" && key == "content":
				if helper.IsJSONNull(b, s.vStart, s.vEnd) {
					dst = append(dst, "null"...)
				} else if b[s.vStart] != '{' {
					if audit != nil {
						audit.AddDroppedField("web_fetch_result.content")
					}
					keep = false
				} else if docType := claudeExtractTypeField(b, s.vStart); docType != "document" {
					if audit != nil {
						audit.AddDroppedItemType("web_fetch_result.content." + docType)
					}
					keep = false
				} else {
					dst = claudeAppendWebFetchDocument(dst, b, s.vStart, s.vEnd, audit)
				}
			case (contentType == "code_execution_result" || contentType == "encrypted_code_execution_result") && key == "content":
				dst, keep = claudeAppendTypedValue(dst, b, s.vStart, s.vEnd, "code_execution_result.content", fsCodeExecOutput, true, audit)
			case contentType == "bash_code_execution_result" && key == "content":
				dst, keep = claudeAppendTypedValue(dst, b, s.vStart, s.vEnd, "bash_code_execution_result.content", fsBashExecOutput, true, audit)
			case contentType == "tool_search_tool_search_result" && key == "tool_references":
				dst, keep = claudeAppendTypedValue(dst, b, s.vStart, s.vEnd, "tool_search_tool_search_result.tool_references", fsToolSearchRef, true, audit)
			default:
				dst = append(dst, b[s.vStart:s.vEnd]...)
			}
			if !keep {
				changed = true
				dst = dst[:mark]
				continue
			}
			if !changed && !bytes.Equal(dst[valMark:], b[s.vStart:s.vEnd]) {
				changed = true
			}
			first = false
		}
		if !changed {
			return append(dst[:objMark], b[vStart:vEnd]...), true
		}
		return append(dst, '}'), true
	default:
		return claudeAppendPickedObject(dst, b, vStart, vEnd, fs, blockType+".content.", audit), true
	}
}

func claudeAppendBlock(dst, b []byte, objStart, objEnd int, audit *relaycommon.ResponsesSanitizeAudit) ([]byte, string, bool) {
	if objStart >= len(b) || b[objStart] != '{' {
		if audit != nil {
			audit.AddDroppedItemType("content_block.untyped")
		}
		return dst, "", false
	}
	blockType := claudeExtractTypeField(b, objStart)
	fs, ok := fsBlockVariants[blockType]
	if !ok {
		if audit != nil {
			if blockType == "" {
				audit.AddDroppedItemType("content_block.untyped")
			} else {
				audit.AddDroppedItemType("content_block." + blockType)
			}
		}
		return dst, "", false
	}

	var advisorFS claudeFieldSet
	if blockType == "advisor_tool_result" {
		var advContentType string
		_, _ = helper.JSONObjectEach(b, objStart, func(kStart, kEnd int, kEsc bool, vStart, _ int) bool {
			if helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "content") {
				if b[vStart] == '{' {
					advContentType = claudeExtractTypeField(b, vStart)
				}
				return false
			}
			return true
		})
		switch advContentType {
		case "advisor_result":
			advisorFS = fsAdvisorResult
		case "advisor_redacted_result":
			advisorFS = fsAdvisorRedacted
		case "advisor_tool_result_error":
			advisorFS = fsAdvisorError
		default:
			var tmp [8]claudeSpan
			claudeCollectMembers(b, objStart, fs, "content."+blockType+".", audit, tmp[:0])
			if audit != nil {
				audit.AddDroppedItemType("advisor_tool_result.unrecognized_content")
			}
			return dst, "", false
		}
	}

	var spanBuf [16]claudeSpan
	spans, clean := claudeCollectMembers(b, objStart, fs, "content."+blockType+".", audit, spanBuf[:0])

	if clean {
		switch blockType {
		case "thinking", "redacted_thinking", "mcp_tool_use", "compaction", "container_upload":
			return append(dst, b[objStart:objEnd]...), blockType, true
		case "text":
			hasCitations := false
			for _, s := range spans {
				if helper.JSONKeyEquals(b, s.kStart, s.kEnd, s.kEsc, "citations") {
					hasCitations = true
					break
				}
			}
			if !hasCitations {
				return append(dst, b[objStart:objEnd]...), blockType, true
			}
		}
	}

	_, hasResultVariants := fsResultVariants[blockType]
	dst = append(dst, '{')
	first := true
	for _, s := range spans {
		mark := len(dst)
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		key := helper.JSONStringValue(b, s.kStart, s.kEnd, s.kEsc)
		var keep, handled bool
		dst, keep, handled = claudeAppendStructuredValue(dst, b, key, s.vStart, s.vEnd, audit)
		if handled {
			if !keep {
				dst = dst[:mark]
				continue
			}
			first = false
			continue
		}
		keep = true
		switch {
		case hasResultVariants && key == "content":
			dst, keep = claudeAppendResultContent(dst, b, blockType, s.vStart, s.vEnd, audit)
		case blockType == "text" && key == "citations":
			dst, keep = claudeAppendTypedValue(dst, b, s.vStart, s.vEnd, "text.citations", fsCitationVariants, true, audit)
		case blockType == "fallback" && (key == "from" || key == "to"):
			dst, keep = claudeAppendChildValue(dst, b, s.vStart, s.vEnd, "fallback."+key, fsFallbackEndpoint, false, audit)
		case blockType == "fallback" && key == "trigger":
			dst, keep = claudeAppendChildValue(dst, b, s.vStart, s.vEnd, "fallback.trigger", fsFallbackTrigger, false, audit)
		case blockType == "mcp_tool_listing" && key == "tools":
			dst, keep = claudeAppendChildValue(dst, b, s.vStart, s.vEnd, "mcp_tool_listing.tools", fsMCPToolListingTool, true, audit)
		case blockType == "advisor_tool_result" && key == "content":
			dst, keep = claudeAppendChildValue(dst, b, s.vStart, s.vEnd, "advisor_tool_result.content", advisorFS, false, audit)
		default:
			dst = append(dst, b[s.vStart:s.vEnd]...)
		}
		if !keep {
			dst = dst[:mark]
			continue
		}
		first = false
	}
	return append(dst, '}'), blockType, true
}

func claudeAppendContentArray(dst, b []byte, vStart int, audit *relaycommon.ResponsesSanitizeAudit) ([]byte, int64) {
	dst = append(dst, '[')
	if vStart >= len(b) || b[vStart] != '[' {
		return append(dst, ']'), 0
	}
	var count int64
	_, _ = helper.JSONArrayEach(b, vStart, func(_ int, eStart, eEnd int) bool {
		mark := len(dst)
		if count > 0 {
			dst = append(dst, ',')
		}
		var keep bool
		dst, _, keep = claudeAppendBlock(dst, b, eStart, eEnd, audit)
		if !keep {
			dst = dst[:mark]
			return true
		}
		count++
		return true
	})
	return append(dst, ']'), count
}

func claudeAppendMessageObject(dst, b []byte, objStart int, opts ClaudeProjectOptions, audit *relaycommon.ResponsesSanitizeAudit) ([]byte, int64) {
	if objStart >= len(b) || b[objStart] != '{' {
		return append(dst, "{}"...), 0
	}
	var spanBuf [20]claudeSpan
	spans := spanBuf[:0]
	var seen uint64
	const bitInputTransform uint64 = 1 << 63

	p := helper.SkipJSONWS(b, objStart+1)
	if p < len(b) && b[p] != '}' {
		for {
			kStart := p
			kEnd, kEsc := helper.ScanJSONStringEnd(b, p)
			p = helper.SkipJSONWS(b, kEnd)
			vStart := helper.SkipJSONWS(b, p+1)
			vEnd := helper.SkipJSONValue(b, vStart)
			key := helper.JSONStringValue(b, kStart, kEnd, kEsc)
			bit := fsMessage[key]
			if bit == 0 && key == "input_transformations" && opts.ThinkingBinding {
				bit = bitInputTransform
			}
			if bit == 0 {
				if audit != nil {
					audit.AddDroppedField(key)
				}
			} else if seen&bit != 0 {
				for i := range spans {
					if spans[i].bit == bit {
						spans[i] = claudeSpan{kStart: kStart, kEnd: kEnd, vStart: vStart, vEnd: vEnd, kEsc: kEsc, bit: bit}
						break
					}
				}
			} else {
				seen |= bit
				spans = append(spans, claudeSpan{kStart: kStart, kEnd: kEnd, vStart: vStart, vEnd: vEnd, kEsc: kEsc, bit: bit})
			}
			p = helper.SkipJSONWS(b, vEnd)
			if b[p] == ',' {
				p = helper.SkipJSONWS(b, p+1)
				continue
			}
			break
		}
	}

	var dropFn func(string)
	if audit != nil {
		dropFn = audit.AddDroppedField
	}

	var contentCount int64
	dst = append(dst, '{')
	first := true
	for _, s := range spans {
		mark := len(dst)
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		key := helper.JSONStringValue(b, s.kStart, s.kEnd, s.kEsc)
		switch key {
		case "content":
			dst, contentCount = claudeAppendContentArray(dst, b, s.vStart, audit)
		case "usage":
			if b[s.vStart] != '{' {
				if audit != nil {
					audit.AddDroppedField(key)
				}
				dst = dst[:mark]
				continue
			}
			dst = helper.AppendClaudeUsageBytes(dst, b, s.vStart, false, dropFn)
		case "input_transformations":
			var keep bool
			dst, keep = claudeAppendTypedValue(dst, b, s.vStart, s.vEnd, "input_transformations", fsInputTransformVariant, true, audit)
			if !keep {
				dst = dst[:mark]
				continue
			}
		default:
			var keep, handled bool
			dst, keep, handled = claudeAppendStructuredValue(dst, b, key, s.vStart, s.vEnd, audit)
			if handled {
				if !keep {
					dst = dst[:mark]
					continue
				}
			} else {
				dst = append(dst, b[s.vStart:s.vEnd]...)
			}
		}
		first = false
	}
	return append(dst, '}'), contentCount
}

// isClaudeErrorPayload is shared with the transport handler so an unclassified
// error member in a successful response cannot bypass public projection.
func isClaudeErrorPayload(payload []byte) bool {
	rootStart := helper.SkipJSONWS(payload, 0)
	if rootStart >= len(payload) || payload[rootStart] != '{' {
		return false
	}
	isErr := false
	_, _ = helper.JSONObjectEach(payload, rootStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if helper.JSONKeyEquals(payload, kStart, kEnd, kEsc, "type") {
			if payload[vStart] == '"' {
				hasEsc := bytes.IndexByte(payload[vStart+1:vEnd-1], '\\') >= 0
				if strings.EqualFold(helper.JSONStringValue(payload, vStart, vEnd, hasEsc), "error") {
					isErr = true
					return false
				}
			}
		} else if helper.JSONKeyEquals(payload, kStart, kEnd, kEsc, "error") {
			if payload[vStart] == '{' {
				if claudeExtractTypeField(payload, vStart) != "" {
					isErr = true
					return false
				}
			}
		}
		return true
	})
	return isErr
}

// ProjectClaudeMessage projects both successful messages and error envelopes.
// Transport handlers neutralize errors before this customer-byte boundary.
func ProjectClaudeMessage(payload []byte, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	return ProjectClaudeMessageFor(payload, ClaudeProjectOptions{}, audit)
}

// ProjectClaudeMessageFor is ProjectClaudeMessage with the request-level beta
// facts that decide which beta-only members this client may see.
func ProjectClaudeMessageFor(payload []byte, opts ClaudeProjectOptions, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	if len(payload) == 0 || !helper.ValidJSONBytes(payload) {
		return payload
	}
	rootStart := helper.SkipJSONWS(payload, 0)
	if rootStart >= len(payload) || payload[rootStart] != '{' {
		return payload
	}
	if isClaudeErrorPayload(payload) {
		out := make([]byte, 0, len(payload))
		var spanBuf [4]claudeSpan
		spans, _ := claudeCollectMembers(payload, rootStart, fsErrorEnvelope, "", audit, spanBuf[:0])
		out = append(out, '{')
		first := true
		for _, s := range spans {
			mark := len(out)
			if !first {
				out = append(out, ',')
			}
			out = append(out, payload[s.kStart:s.kEnd]...)
			out = append(out, ':')
			if helper.JSONKeyEquals(payload, s.kStart, s.kEnd, s.kEsc, "error") {
				var keep bool
				out, keep = claudeAppendChildValue(out, payload, s.vStart, s.vEnd, "error", fsErrorBody, false, audit)
				if !keep {
					out = out[:mark]
					continue
				}
			} else {
				out = append(out, payload[s.vStart:s.vEnd]...)
			}
			first = false
		}
		return append(out, '}')
	}
	out := make([]byte, 0, len(payload))
	out, _ = claudeAppendMessageObject(out, payload, rootStart, opts, audit)
	return out
}

// ProjectClaudeStreamFrame rewrites one SSE frame onto the public schema. The
// second return value is false when the frame carries nothing a client can use
// (an unknown event, or the remainder of a block that was dropped), in which
// case the caller must not forward it. plan may be nil for a one-off frame.
func ProjectClaudeStreamFrame(payload []byte, opts ClaudeProjectOptions, audit *relaycommon.ResponsesSanitizeAudit, plan *ClaudeStreamPlan) ([]byte, bool) {
	if len(payload) == 0 || !helper.ValidJSONBytes(payload) {
		return payload, true
	}
	rootStart := helper.SkipJSONWS(payload, 0)
	if rootStart >= len(payload) || payload[rootStart] != '{' {
		return payload, true
	}

	type frameMember struct {
		kStart, kEnd int
		vStart, vEnd int
		kEsc         bool
	}
	var memBuf [16]frameMember
	members := memBuf[:0]

	typeIdx := -1
	indexIdx := -1
	msgIdx := -1
	blockIdx := -1
	deltaIdx := -1
	usageIdx := -1
	errIdx := -1
	var eventType string
	extraKeys := false

	p := helper.SkipJSONWS(payload, rootStart+1)
	if p < len(payload) && payload[p] != '}' {
		for {
			kStart := p
			kEnd, kEsc := helper.ScanJSONStringEnd(payload, p)
			p = helper.SkipJSONWS(payload, kEnd)
			vStart := helper.SkipJSONWS(payload, p+1)
			vEnd := helper.SkipJSONValue(payload, vStart)
			idx := len(members)
			members = append(members, frameMember{kStart: kStart, kEnd: kEnd, vStart: vStart, vEnd: vEnd, kEsc: kEsc})
			key := helper.JSONStringValue(payload, kStart, kEnd, kEsc)
			switch key {
			case "type":
				if typeIdx < 0 {
					typeIdx = idx
					switch payload[vStart] {
					case '"':
						hasEsc := bytes.IndexByte(payload[vStart+1:vEnd-1], '\\') >= 0
						eventType = helper.JSONStringValue(payload, vStart, vEnd, hasEsc)
					case 'n':
						eventType = ""
					default:
						eventType = helper.BytesToStringRO(payload[vStart:vEnd])
					}
				} else {
					extraKeys = true
				}
			case "index":
				if indexIdx < 0 {
					indexIdx = idx
				} else {
					extraKeys = true
				}
			case "message":
				if msgIdx < 0 {
					msgIdx = idx
				} else {
					extraKeys = true
				}
			case "content_block":
				if blockIdx < 0 {
					blockIdx = idx
				} else {
					extraKeys = true
				}
			case "delta":
				if deltaIdx < 0 {
					deltaIdx = idx
				} else {
					extraKeys = true
				}
			case "usage":
				if usageIdx < 0 {
					usageIdx = idx
				} else {
					extraKeys = true
				}
			case "error":
				if errIdx < 0 {
					errIdx = idx
				} else {
					extraKeys = true
				}
			default:
				extraKeys = true
			}
			p = helper.SkipJSONWS(payload, vEnd)
			if payload[p] == ',' {
				p = helper.SkipJSONWS(payload, p+1)
				continue
			}
			break
		}
	}

	var index int64
	if eventType == "content_block_start" || eventType == "content_block_delta" || eventType == "content_block_stop" {
		if indexIdx < 0 {
			audit.AddDroppedFrame(eventType)
			return nil, false
		}
		im := members[indexIdx]
		if !helper.IsJSONNumberStart(payload[im.vStart]) {
			audit.AddDroppedFrame(eventType)
			return nil, false
		}
		var err error
		index, err = strconv.ParseInt(helper.BytesToStringRO(payload[im.vStart:im.vEnd]), 10, 64)
		if err != nil || index < 0 {
			audit.AddDroppedFrame(eventType)
			return nil, false
		}
	}

	// Zero-allocation fast path for clean content_block_delta frames.
	if eventType == "content_block_delta" {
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
		if deltaIdx < 0 || payload[members[deltaIdx].vStart] != '{' {
			audit.AddDroppedItemType("delta.untyped")
			audit.AddDroppedFrame(eventType)
			return nil, false
		}
		dm := members[deltaIdx]
		kind := claudeExtractTypeField(payload, dm.vStart)
		deltaFS, ok := fsDeltaVariants[kind]
		if !ok || (plan != nil && !slices.Contains(claudeDeltaBlockTypes[kind], block.kind)) {
			if kind == "" {
				kind = "untyped"
			}
			audit.AddDroppedItemType("delta." + kind)
			audit.AddDroppedFrame(eventType)
			return nil, false
		}

		if !extraKeys && len(members) == 3 && public == index && kind != "citations_delta" {
			var seen uint64
			deltaClean := true
			dp := helper.SkipJSONWS(payload, dm.vStart+1)
			if dp < len(payload) && payload[dp] != '}' {
				for {
					dkStart := dp
					dkEnd, dkEsc := helper.ScanJSONStringEnd(payload, dp)
					dp = helper.SkipJSONWS(payload, dkEnd)
					dvStart := helper.SkipJSONWS(payload, dp+1)
					dvEnd := helper.SkipJSONValue(payload, dvStart)
					bit := deltaFS[helper.JSONStringValue(payload, dkStart, dkEnd, dkEsc)]
					if bit == 0 || seen&bit != 0 {
						deltaClean = false
						break
					}
					seen |= bit
					dp = helper.SkipJSONWS(payload, dvEnd)
					if payload[dp] == ',' {
						dp = helper.SkipJSONWS(payload, dp+1)
						continue
					}
					break
				}
			}
			if deltaClean {
				return payload, true
			}
		}

		out := make([]byte, 0, len(payload))
		out = append(out, `{"type":`...)
		if typeIdx >= 0 {
			out = append(out, payload[members[typeIdx].vStart:members[typeIdx].vEnd]...)
		} else {
			out = append(out, `""`...)
		}
		out = append(out, `,"delta":`...)
		if kind == "citations_delta" {
			out = claudeAppendCitationsDelta(out, payload, dm.vStart, dm.vEnd, deltaFS, audit)
		} else {
			out = claudeAppendPickedObject(out, payload, dm.vStart, dm.vEnd, deltaFS, "delta."+kind+".", audit)
		}
		out = append(out, `,"index":`...)
		out = strconv.AppendInt(out, public, 10)
		out = append(out, '}')
		if audit != nil && (extraKeys || len(members) != 3) {
			for _, m := range members {
				key := helper.JSONStringValue(payload, m.kStart, m.kEnd, m.kEsc)
				if key != "type" && key != "delta" && key != "index" {
					audit.AddDroppedField(key)
				}
			}
		}
		return out, true
	}

	const (
		keptType uint8 = 1 << iota
		keptMessage
		keptIndex
		keptBlock
		keptDelta
		keptUsage
		keptError
	)
	var keptMask uint8
	out := make([]byte, 0, len(payload))
	out = append(out, `{"type":`...)
	if typeIdx >= 0 {
		out = append(out, payload[members[typeIdx].vStart:members[typeIdx].vEnd]...)
	} else {
		out = append(out, `""`...)
	}
	keptMask |= keptType

	switch eventType {
	case "message_start":
		if plan != nil {
			*plan = ClaudeStreamPlan{}
		}
		if msgIdx >= 0 && payload[members[msgIdx].vStart] == '{' {
			out = append(out, `,"message":`...)
			var contentCount int64
			out, contentCount = claudeAppendMessageObject(out, payload, members[msgIdx].vStart, opts, audit)
			keptMask |= keptMessage
			if plan != nil {
				plan.next = contentCount
			}
		}
	case "content_block_start":
		if blockIdx < 0 || payload[members[blockIdx].vStart] != '{' {
			if plan != nil {
				delete(plan.active, index)
			}
			if audit != nil {
				audit.AddDroppedItemType("content_block.untyped")
				audit.AddDroppedFrame(eventType)
			}
			return nil, false
		}
		bm := members[blockIdx]
		blockBuf := make([]byte, 0, bm.vEnd-bm.vStart)
		var blockKind string
		var keep bool
		blockBuf, blockKind, keep = claudeAppendBlock(blockBuf, payload, bm.vStart, bm.vEnd, audit)
		if !keep {
			if plan != nil {
				delete(plan.active, index)
			}
			audit.AddDroppedFrame(eventType)
			return nil, false
		}
		public := index
		if plan != nil {
			if _, duplicate := plan.active[index]; duplicate {
				audit.AddDroppedFrame(eventType)
				return nil, false
			}
			if plan.active == nil {
				plan.active = make(map[int64]claudeOpenBlock)
			}
			public = plan.next
			plan.next++
			plan.active[index] = claudeOpenBlock{index: public, kind: blockKind}
		}
		out = append(out, `,"index":`...)
		out = strconv.AppendInt(out, public, 10)
		out = append(out, `,"content_block":`...)
		out = append(out, blockBuf...)
		keptMask |= keptIndex | keptBlock
	case "content_block_stop":
		public := index
		if plan != nil {
			block, found := plan.active[index]
			if !found {
				audit.AddDroppedFrame(eventType)
				return nil, false
			}
			public = block.index
			delete(plan.active, index)
		}
		out = append(out, `,"index":`...)
		out = strconv.AppendInt(out, public, 10)
		keptMask |= keptIndex
	case "message_delta":
		if deltaIdx >= 0 && payload[members[deltaIdx].vStart] == '{' {
			out = append(out, `,"delta":`...)
			out = claudeAppendMessageDeltaObject(out, payload, members[deltaIdx].vStart, members[deltaIdx].vEnd, audit)
			keptMask |= keptDelta
		}
		if usageIdx >= 0 && payload[members[usageIdx].vStart] == '{' {
			out = append(out, `,"usage":`...)
			var dropFn func(string)
			if audit != nil {
				dropFn = audit.AddDroppedField
			}
			out = helper.AppendClaudeUsageBytes(out, payload, members[usageIdx].vStart, true, dropFn)
			keptMask |= keptUsage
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
		if errIdx >= 0 && payload[members[errIdx].vStart] == '{' {
			out = append(out, `,"error":`...)
			out = claudeAppendPickedObject(out, payload, members[errIdx].vStart, members[errIdx].vEnd, fsErrorBody, "error.", audit)
			keptMask |= keptError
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
	out = append(out, '}')

	if audit != nil {
		for _, m := range members {
			key := helper.JSONStringValue(payload, m.kStart, m.kEnd, m.kEsc)
			var isKept bool
			switch key {
			case "type":
				isKept = keptMask&keptType != 0
			case "message":
				isKept = keptMask&keptMessage != 0
			case "index":
				isKept = keptMask&keptIndex != 0
			case "content_block":
				isKept = keptMask&keptBlock != 0
			case "delta":
				isKept = keptMask&keptDelta != 0
			case "usage":
				isKept = keptMask&keptUsage != 0
			case "error":
				isKept = keptMask&keptError != 0
			}
			if !isKept {
				audit.AddDroppedField(key)
			}
		}
	}
	return out, true
}

func claudeAppendCitationsDelta(dst, b []byte, objStart, objEnd int, fs claudeFieldSet, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	var spanBuf [4]claudeSpan
	spans, _ := claudeCollectMembers(b, objStart, fs, "delta.citations_delta.", audit, spanBuf[:0])
	dst = append(dst, '{')
	first := true
	for _, s := range spans {
		mark := len(dst)
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		if helper.JSONKeyEquals(b, s.kStart, s.kEnd, s.kEsc, "citation") {
			var keep bool
			dst, keep = claudeAppendTypedValue(dst, b, s.vStart, s.vEnd, "delta.citation", fsCitationVariants, false, audit)
			if !keep {
				dst = dst[:mark]
				continue
			}
		} else {
			dst = append(dst, b[s.vStart:s.vEnd]...)
		}
		first = false
	}
	return append(dst, '}')
}

func claudeAppendMessageDeltaObject(dst, b []byte, objStart, objEnd int, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	var spanBuf [8]claudeSpan
	spans, _ := claudeCollectMembers(b, objStart, fsMessageDelta, "delta.", audit, spanBuf[:0])
	dst = append(dst, '{')
	first := true
	for _, s := range spans {
		mark := len(dst)
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, b[s.kStart:s.kEnd]...)
		dst = append(dst, ':')
		key := helper.JSONStringValue(b, s.kStart, s.kEnd, s.kEsc)
		var keep, handled bool
		dst, keep, handled = claudeAppendStructuredValue(dst, b, key, s.vStart, s.vEnd, audit)
		if handled {
			if !keep {
				dst = dst[:mark]
				continue
			}
		} else {
			dst = append(dst, b[s.vStart:s.vEnd]...)
		}
		first = false
	}
	return append(dst, '}')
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
