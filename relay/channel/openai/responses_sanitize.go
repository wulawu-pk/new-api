package openai

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// Each field has one bit within its object, for first-occurrence semantics.
// A suffix after ':' names the nested schema; 'raw' is protocol-defined free-form JSON.
type responseField struct {
	bit  uint64
	kind string
}
type responseSchema map[string]responseField

func fields(spec string) responseSchema {
	s := responseSchema{}
	for i, entry := range strings.Fields(spec) {
		name, kind, _ := strings.Cut(entry, ":")
		s[name] = responseField{1 << i, kind}
	}
	return s
}

var echoSchema = fields("instructions safety_identifier user prompt_cache_key prompt_cache_retention metadata store tools tool_choice temperature top_p text reasoning truncation max_output_tokens parallel_tool_calls top_logprobs max_tool_calls prompt background previous_response_id conversation context_management service_tier")

type ResponsesEchoFields struct {
	members        []byte
	codexTurnState bool
}

func (echo *ResponsesEchoFields) AllowCodexTurnState(userAgent string) *ResponsesEchoFields {
	const prefix = "codex_cli"
	const maxUserAgentBytes = 1024
	ua := strings.TrimSpace(userAgent)
	allow := len(userAgent) <= maxUserAgentBytes && len(ua) >= len(prefix) && strings.EqualFold(ua[:len(prefix)], prefix)
	if echo == nil {
		if !allow {
			return nil
		}
		echo = &ResponsesEchoFields{}
	}
	echo.codexTurnState = allow
	return echo
}

func ExtractResponsesEchoFieldsFromBytes(body []byte) *ResponsesEchoFields {
	if !helper.ValidJSONBytes(body) {
		return nil
	}
	rootStart := helper.SkipJSONWS(body, 0)
	if rootStart >= len(body) || body[rootStart] != '{' {
		return nil
	}
	var out []byte
	var seen uint64
	_, _ = helper.JSONObjectEach(body, rootStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		key := helper.JSONStringValue(body, kStart, kEnd, kEsc)
		f := echoSchema[key]
		if f.bit != 0 && seen&f.bit == 0 {
			seen |= f.bit
			if len(out) > 0 {
				out = append(out, ',')
			}
			out = append(out, body[kStart:kEnd]...)
			out = append(out, ':')
			out = append(out, body[vStart:vEnd]...)
		}
		return true
	})
	return &ResponsesEchoFields{members: out}
}
func ExtractResponsesEchoFields(c *gin.Context, info *relaycommon.RelayInfo) *ResponsesEchoFields {
	var userAgent string
	if c != nil {
		if c.Request != nil {
			userAgent = c.Request.UserAgent()
		}
		v, _ := c.Get(common.KeyBodyStorage)
		if storage, ok := v.(common.BodyStorage); ok && !storage.IsDisk() {
			if raw, err := storage.Bytes(); err == nil {
				if echo := ExtractResponsesEchoFieldsFromBytes(raw); echo != nil {
					return echo.AllowCodexTurnState(userAgent)
				}
			}
		}
	}
	var echo *ResponsesEchoFields
	if info != nil {
		switch req := info.Request.(type) {
		case *dto.OpenAIResponsesRequest:
			echo = responsesEchoFromRequest(req)
		case *dto.OpenAIResponsesCompactionRequest:
			echo = compactionEchoFromRequest(req)
		}
	}
	return echo.AllowCodexTurnState(userAgent)
}

// echoMembersBuilder collects only the echo fields the client explicitly sent.
// The typed fallback must not serialize the whole request: its input can carry
// large inline images or files that no echo field needs.
type echoMembersBuilder struct{ members bytes.Buffer }

func (b *echoMembersBuilder) addRaw(name string, raw []byte) {
	if len(raw) == 0 {
		return
	}
	if b.members.Len() > 0 {
		b.members.WriteByte(',')
	}
	b.members.WriteByte('"')
	b.members.WriteString(name)
	b.members.WriteByte('"')
	b.members.WriteByte(':')
	b.members.Write(raw)
}

func (b *echoMembersBuilder) addValue(name string, value any) {
	data, err := common.Marshal(value)
	if err == nil {
		b.addRaw(name, data)
	}
}

func (b *echoMembersBuilder) result() *ResponsesEchoFields {
	if b.members.Len() == 0 {
		return nil
	}
	return &ResponsesEchoFields{members: b.members.Bytes()}
}

func responsesEchoFromRequest(req *dto.OpenAIResponsesRequest) *ResponsesEchoFields {
	if req == nil {
		return nil
	}
	var b echoMembersBuilder
	b.addRaw("instructions", req.Instructions)
	b.addRaw("safety_identifier", req.SafetyIdentifier)
	b.addRaw("user", req.User)
	b.addRaw("prompt_cache_key", req.PromptCacheKey)
	b.addRaw("prompt_cache_retention", req.PromptCacheRetention)
	b.addRaw("metadata", req.Metadata)
	b.addRaw("store", req.Store)
	b.addRaw("tools", req.Tools)
	b.addRaw("tool_choice", req.ToolChoice)
	b.addRaw("text", req.Text)
	b.addRaw("truncation", req.Truncation)
	b.addRaw("parallel_tool_calls", req.ParallelToolCalls)
	b.addRaw("prompt", req.Prompt)
	b.addRaw("conversation", req.Conversation)
	b.addRaw("context_management", req.ContextManagement)
	if req.MaxOutputTokens != nil {
		b.addValue("max_output_tokens", *req.MaxOutputTokens)
	}
	if req.TopLogProbs != nil {
		b.addValue("top_logprobs", *req.TopLogProbs)
	}
	if req.MaxToolCalls != nil {
		b.addValue("max_tool_calls", *req.MaxToolCalls)
	}
	if req.Temperature != nil {
		b.addValue("temperature", *req.Temperature)
	}
	if req.TopP != nil {
		b.addValue("top_p", *req.TopP)
	}
	if req.Reasoning != nil {
		b.addValue("reasoning", req.Reasoning)
	}
	if req.PreviousResponseID != "" {
		b.addValue("previous_response_id", req.PreviousResponseID)
	}
	if req.ServiceTier != "" {
		b.addValue("service_tier", req.ServiceTier)
	}
	return b.result()
}

func compactionEchoFromRequest(req *dto.OpenAIResponsesCompactionRequest) *ResponsesEchoFields {
	if req == nil {
		return nil
	}
	var b echoMembersBuilder
	b.addRaw("instructions", req.Instructions)
	b.addRaw("tools", req.Tools)
	b.addRaw("parallel_tool_calls", req.ParallelToolCalls)
	b.addRaw("prompt_cache_key", req.PromptCacheKey)
	b.addRaw("prompt_cache_retention", req.PromptCacheRetention)
	b.addRaw("text", req.Text)
	if req.Reasoning != nil {
		b.addValue("reasoning", req.Reasoning)
	}
	if req.ServiceTier != "" {
		b.addValue("service_tier", req.ServiceTier)
	}
	return b.result()
}

var codexMetadataSchema = fields("type sequence_number:num headers:codexHeaders")

var responseSchemas = map[string]responseSchema{
	"codexHeaders":  fields("x-codex-turn-state:str"),
	"response":      fields("id object created_at completed_at status model output:[]item usage:usage error:responseError incomplete_details:incomplete"),
	"compact":       fields("id object created_at output:[]item usage:usage error:responseError"),
	"event":         fields("type sequence_number item_id output_index content_index summary_index annotation_index delta text refusal arguments input name call_id code message param obfuscation partial_image_b64 partial_image_index logprobs:[]logprob status event_id stream_id response_id response:response item:item part:part annotation:annotation error:eventError"),
	"errorEvent":    fields("type sequence_number status event_id stream_id response_id code message param error:eventError"),
	"responseError": fields("code message"), "incomplete": fields("reason"), "eventError": fields("type code message param"),
	"annotation": fields("type url title start_index end_index file_id filename index container_id"), "logprob": fields("token bytes:[]num logprob:num top_logprobs:[]token"), "token": fields("token bytes:[]num logprob:num"),
	"webAction": fields("type query queries:[]str url pattern sources:[]source"), "source": fields("type url"), "result": fields("file_id filename score:num text attributes:raw"), "codeOutput": fields("type logs url"), "tool": fields("name description input_schema:raw annotations:raw"),
	"shellAction": fields("type command:[]str commands:[]str timeout_ms:num working_directory env:raw user max_output_length:num"), "operation": fields("type path diff"), "computerAction": fields("type x:num y:num button keys:[]str text scroll_x:num scroll_y:num path:[]point ms:num"), "check": fields("id code message"), "point": fields("x:num y:num"),
}
var itemSchemas = map[string]responseSchema{
	"message": fields("id type status role content:[]part"), "reasoning": fields("id type status summary:[]reasonPart content:[]reasonPart encrypted_content"), "compaction": fields("id type encrypted_content"),
	"function_call": fields("id type status call_id name namespace arguments"), "function_call_output": fields("id type status call_id output:raw"), "custom_tool_call": fields("id type status call_id name namespace input"), "custom_tool_call_output": fields("id type status call_id output:raw"),
	"web_search_call": fields("id type status action:webAction"), "file_search_call": fields("id type status queries:[]str results:[]result"), "image_generation_call": fields("id type status result revised_prompt quality size background output_format"), "code_interpreter_call": fields("id type status container_id code outputs:[]codeOutput"),
	"mcp_call": fields("id type status server_label name arguments:raw output:raw error:raw approval_request_id"), "mcp_list_tools": fields("id type server_label tools:[]tool error:raw"), "mcp_approval_request": fields("id type server_label name arguments:raw"), "mcp_approval_response": fields("id type approval_request_id approve reason"),
	"local_shell_call": fields("id type status call_id action:shellAction"), "shell_call": fields("id type status call_id action:shellAction"), "local_shell_call_output": fields("id type status call_id output:raw max_output_length"), "shell_call_output": fields("id type status call_id output:raw max_output_length"),
	"apply_patch_call": fields("id type status call_id operation:operation"), "apply_patch_call_output": fields("id type status call_id output:raw"), "computer_call": fields("id type status call_id action:computerAction pending_safety_checks:[]check"), "computer_call_output": fields("id type status call_id output:raw acknowledged_safety_checks:[]check"), "item_reference": fields("id type"),
}
var partSchemas = map[string]responseSchema{
	"output_text": fields("type text annotations:[]annotation logprobs:[]logprob"), "refusal": fields("type refusal"), "summary_text": fields("type text"), "reasoning_text": fields("type text"), "input_text": fields("type text"), "input_image": fields("type image_url file_id detail"), "input_file": fields("type file_id filename file_data file_url"), "input_audio": fields("type data format"),
}
var allowedEvents = func() map[string]bool {
	events := map[string]bool{"error": true}
	for prefix, suffixes := range map[string]string{
		"response":             "created in_progress queued completed incomplete failed done cancelled canceled error",
		"response.output_item": "added done", "response.content_part": "added done", "response.output_text": "delta done", "response.output_text.annotation": "added", "response.refusal": "delta done", "response.function_call_arguments": "delta done", "response.custom_tool_call_input": "delta done", "response.reasoning_summary_part": "added done", "response.reasoning_summary_text": "delta done", "response.reasoning_text": "delta done",
		"response.file_search_call": "in_progress searching completed", "response.web_search_call": "in_progress searching completed", "response.image_generation_call": "in_progress generating partial_image completed", "response.mcp_call": "in_progress completed failed", "response.mcp_call_arguments": "delta done", "response.mcp_list_tools": "in_progress completed failed", "response.code_interpreter_call": "in_progress interpreting completed", "response.code_interpreter_call_code": "delta done", "response.audio": "delta done", "response.audio.transcript": "delta done",
	} {
		for _, suffix := range strings.Fields(suffixes) {
			events[prefix+"."+suffix] = true
		}
	}
	return events
}()

type respKind uint8

const (
	rkScalar respKind = iota
	rkRaw
	rkStr
	rkNum
	rkObject
	rkNullableObject
	rkUsage
	rkItem
	rkPart
	rkReasonPart
	rkArray
)

type compiledRespField struct {
	bit        uint64
	kind       respKind
	elemKind   respKind
	schema     *compiledRespSchema
	isResponse bool
}

type compiledRespSchema struct {
	fields map[string]compiledRespField
}

var (
	compiledResponseSchemas map[string]*compiledRespSchema
	compiledItemSchemas     map[string]*compiledRespSchema
	compiledPartSchemas     map[string]*compiledRespSchema
	compiledCodexMetadata   *compiledRespSchema
	compiledReasoningText   *compiledRespSchema
	compiledEventSchema     *compiledRespSchema
	compiledErrorEvent      *compiledRespSchema
	compiledResponseRoot    *compiledRespSchema
	compiledCompactRoot     *compiledRespSchema
)

func init() {
	compiledResponseSchemas = make(map[string]*compiledRespSchema, len(responseSchemas))
	for name := range responseSchemas {
		compiledResponseSchemas[name] = &compiledRespSchema{}
	}
	compiledItemSchemas = make(map[string]*compiledRespSchema, len(itemSchemas))
	for name := range itemSchemas {
		compiledItemSchemas[name] = &compiledRespSchema{}
	}
	compiledPartSchemas = make(map[string]*compiledRespSchema, len(partSchemas))
	for name := range partSchemas {
		compiledPartSchemas[name] = &compiledRespSchema{}
	}
	compiledCodexMetadata = &compiledRespSchema{}

	compileKind := func(kind string) (respKind, *compiledRespSchema, bool) {
		switch kind {
		case "":
			return rkScalar, nil, false
		case "raw":
			return rkRaw, nil, false
		case "str":
			return rkStr, nil, false
		case "num":
			return rkNum, nil, false
		case "usage":
			return rkUsage, nil, false
		case "item":
			return rkItem, nil, false
		case "part":
			return rkPart, nil, false
		case "reasonPart":
			return rkReasonPart, nil, false
		case "responseError", "incomplete", "eventError":
			return rkNullableObject, compiledResponseSchemas[kind], false
		default:
			return rkObject, compiledResponseSchemas[kind], kind == "response"
		}
	}

	compileOne := func(dst *compiledRespSchema, src responseSchema) {
		dst.fields = make(map[string]compiledRespField, len(src))
		for name, f := range src {
			cf := compiledRespField{bit: f.bit}
			if elem, ok := strings.CutPrefix(f.kind, "[]"); ok {
				cf.kind = rkArray
				cf.elemKind, cf.schema, cf.isResponse = compileKind(elem)
			} else {
				cf.kind, cf.schema, cf.isResponse = compileKind(f.kind)
			}
			dst.fields[name] = cf
		}
	}

	for name, src := range responseSchemas {
		compileOne(compiledResponseSchemas[name], src)
	}
	for name, src := range itemSchemas {
		compileOne(compiledItemSchemas[name], src)
	}
	for name, src := range partSchemas {
		compileOne(compiledPartSchemas[name], src)
	}
	compileOne(compiledCodexMetadata, codexMetadataSchema)

	compiledReasoningText = compiledPartSchemas["reasoning_text"]
	compiledEventSchema = compiledResponseSchemas["event"]
	compiledErrorEvent = compiledResponseSchemas["errorEvent"]
	compiledResponseRoot = compiledResponseSchemas["response"]
	compiledCompactRoot = compiledResponseSchemas["compact"]
}

type respMember struct {
	kStart, kEnd int
	vStart, vEnd int
	kEsc         bool
}

func extractFirstTypeField(b []byte, objStart int) string {
	var res string
	_, _ = helper.JSONObjectEach(b, objStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if !helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "type") {
			return true
		}
		switch b[vStart] {
		case '"':
			hasEsc := bytes.IndexByte(b[vStart+1:vEnd-1], '\\') >= 0
			res = helper.JSONStringValue(b, vStart, vEnd, hasEsc)
		case 'n':
			res = ""
		default:
			res = helper.BytesToStringRO(b[vStart:vEnd])
		}
		return false
	})
	return res
}

type auditEntry struct {
	kind uint8 // 0=field, 1=itemType, 2=frame
	name string
}

type responseWriter struct {
	buf      []byte
	echo     *ResponsesEchoFields
	audit    *relaycommon.ResponsesSanitizeAudit
	dropFn   func(string)
	auditBuf [16]auditEntry
	audits   []auditEntry
	deferred bool
}

func (w *responseWriter) recordField(name string) {
	if w.audit == nil {
		return
	}
	if w.deferred {
		w.audits = append(w.audits, auditEntry{kind: 0, name: name})
		return
	}
	w.audit.AddDroppedField(name)
}

func (w *responseWriter) recordItemType(name string) {
	if w.audit == nil {
		return
	}
	if w.deferred {
		w.audits = append(w.audits, auditEntry{kind: 1, name: name})
		return
	}
	w.audit.AddDroppedItemType(name)
}

func (w *responseWriter) flushAudits() {
	if w.audit == nil {
		return
	}
	for _, e := range w.audits {
		switch e.kind {
		case 0:
			w.audit.AddDroppedField(e.name)
		case 1:
			w.audit.AddDroppedItemType(e.name)
		case 2:
			w.audit.AddDroppedFrame(e.name)
		}
	}
}

func (w *responseWriter) ensureDropFn() func(string) {
	if w.audit == nil {
		return nil
	}
	if w.dropFn == nil {
		w.dropFn = w.recordField
	}
	return w.dropFn
}

func (w *responseWriter) writeSingleValueV(b []byte, vStart int, kind respKind, schema *compiledRespSchema, isResponse bool) (int, bool) {
	if vStart >= len(b) {
		return -1, false
	}
	c := b[vStart]
	switch kind {
	case rkScalar:
		if c == '{' || c == '[' {
			end := helper.ValidJSONValueEnd(b, vStart)
			return end, false
		}
		var end int
		switch c {
		case '"':
			end, _ = helper.ValidJSONStringEnd(b, vStart)
		case 't':
			if vStart+4 <= len(b) && b[vStart+1] == 'r' && b[vStart+2] == 'u' && b[vStart+3] == 'e' {
				end = vStart + 4
			} else {
				return -1, false
			}
		case 'f':
			if vStart+5 <= len(b) && b[vStart+1] == 'a' && b[vStart+2] == 'l' && b[vStart+3] == 's' && b[vStart+4] == 'e' {
				end = vStart + 5
			} else {
				return -1, false
			}
		case 'n':
			if vStart+4 <= len(b) && b[vStart+1] == 'u' && b[vStart+2] == 'l' && b[vStart+3] == 'l' {
				end = vStart + 4
			} else {
				return -1, false
			}
		default:
			end = helper.ValidJSONNumberEnd(b, vStart)
		}
		if end < 0 {
			return -1, false
		}
		w.buf = append(w.buf, b[vStart:end]...)
		return end, true
	case rkRaw:
		end := helper.ValidJSONValueEnd(b, vStart)
		if end < 0 {
			return -1, false
		}
		w.buf = append(w.buf, b[vStart:end]...)
		return end, true
	case rkStr:
		if c != '"' {
			return helper.ValidJSONValueEnd(b, vStart), false
		}
		end, _ := helper.ValidJSONStringEnd(b, vStart)
		if end < 0 {
			return -1, false
		}
		w.buf = append(w.buf, b[vStart:end]...)
		return end, true
	case rkNum:
		if !helper.IsJSONNumberStart(c) {
			return helper.ValidJSONValueEnd(b, vStart), false
		}
		end := helper.ValidJSONNumberEnd(b, vStart)
		if end < 0 {
			return -1, false
		}
		w.buf = append(w.buf, b[vStart:end]...)
		return end, true
	case rkUsage:
		if c == 'n' {
			if vStart+4 <= len(b) && b[vStart+1] == 'u' && b[vStart+2] == 'l' && b[vStart+3] == 'l' {
				w.buf = append(w.buf, "null"...)
				return vStart + 4, true
			}
			return -1, false
		}
		if c != '{' {
			return helper.ValidJSONValueEnd(b, vStart), false
		}
		var end int
		w.buf, end = helper.AppendResponsesUsageValidated(w.buf, b, vStart, w.ensureDropFn())
		if end < 0 {
			return -1, false
		}
		return end, true
	case rkNullableObject:
		if c == 'n' {
			if vStart+4 <= len(b) && b[vStart+1] == 'u' && b[vStart+2] == 'l' && b[vStart+3] == 'l' {
				w.buf = append(w.buf, "null"...)
				return vStart + 4, true
			}
			return -1, false
		}
		if c != '{' {
			return helper.ValidJSONValueEnd(b, vStart), false
		}
		end := w.writeObjectV(b, vStart, schema, false)
		return end, end >= 0
	case rkObject:
		if c != '{' {
			return helper.ValidJSONValueEnd(b, vStart), false
		}
		end := w.writeObjectV(b, vStart, schema, isResponse)
		return end, end >= 0
	case rkItem, rkPart, rkReasonPart:
		if c != '{' {
			return helper.ValidJSONValueEnd(b, vStart), false
		}
		name, ok := extractFirstTypeFieldSafe(b, vStart)
		if !ok {
			return -1, false
		}
		var s *compiledRespSchema
		switch kind {
		case rkItem:
			s = compiledItemSchemas[name]
		case rkPart:
			s = compiledPartSchemas[name]
		case rkReasonPart:
			if compiledPartSchemas[name] != nil {
				s = compiledReasoningText
			}
		}
		if s == nil {
			end := helper.ValidJSONValueEnd(b, vStart)
			if end < 0 {
				return -1, false
			}
			w.recordItemType(name)
			return end, false
		}
		end := w.writeObjectV(b, vStart, s, false)
		return end, end >= 0
	}
	return -1, false
}

func extractFirstTypeFieldSafe(b []byte, objStart int) (string, bool) {
	p := helper.SkipJSONWS(b, objStart+1)
	if p >= len(b) {
		return "", false
	}
	if b[p] == '}' {
		return "", true
	}
	for {
		if b[p] != '"' {
			return "", false
		}
		kStart := p
		kEnd, kEsc := helper.ScanJSONStringEnd(b, p)
		if kEnd < 0 {
			return "", false
		}
		p = helper.SkipJSONWS(b, kEnd)
		if p >= len(b) || b[p] != ':' {
			return "", false
		}
		vStart := helper.SkipJSONWS(b, p+1)
		if vStart >= len(b) {
			return "", false
		}
		if helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "type") {
			vEnd := helper.SkipJSONValue(b, vStart)
			if vEnd < 0 {
				return "", false
			}
			switch b[vStart] {
			case '"':
				hasEsc := bytes.IndexByte(b[vStart+1:vEnd-1], '\\') >= 0
				return helper.JSONStringValue(b, vStart, vEnd, hasEsc), true
			case 'n':
				return "", true
			default:
				return helper.BytesToStringRO(b[vStart:vEnd]), true
			}
		}
		vEnd := helper.SkipJSONValue(b, vStart)
		if vEnd < 0 {
			return "", false
		}
		p = helper.SkipJSONWS(b, vEnd)
		if p >= len(b) {
			return "", false
		}
		if b[p] == ',' {
			p = helper.SkipJSONWS(b, p+1)
			if p >= len(b) {
				return "", false
			}
			continue
		}
		if b[p] == '}' {
			return "", true
		}
		return "", false
	}
}

func (w *responseWriter) writeFieldValueV(b []byte, vStart int, f compiledRespField, fieldName string) (int, bool) {
	if f.kind != rkArray {
		return w.writeSingleValueV(b, vStart, f.kind, f.schema, f.isResponse)
	}
	if vStart >= len(b) {
		return -1, false
	}
	if b[vStart] != '[' {
		return helper.ValidJSONValueEnd(b, vStart), false
	}
	p := helper.SkipJSONWS(b, vStart+1)
	if p >= len(b) {
		return -1, false
	}
	w.buf = append(w.buf, '[')
	if b[p] == ']' {
		w.buf = append(w.buf, ']')
		return p + 1, true
	}
	first := true
	for {
		mark := len(w.buf)
		if !first {
			w.buf = append(w.buf, ',')
		}
		eEnd, ok := w.writeSingleValueV(b, p, f.elemKind, f.schema, f.isResponse)
		if eEnd < 0 {
			return -1, false
		}
		if ok {
			first = false
		} else {
			w.buf = w.buf[:mark]
			if fieldName != "" {
				w.recordField(fieldName)
			}
		}
		p = helper.SkipJSONWS(b, eEnd)
		if p >= len(b) {
			return -1, false
		}
		if b[p] == ',' {
			p = helper.SkipJSONWS(b, p+1)
			if p >= len(b) {
				return -1, false
			}
			continue
		}
		if b[p] == ']' {
			w.buf = append(w.buf, ']')
			return p + 1, true
		}
		return -1, false
	}
}

func (w *responseWriter) writeMemberV(b []byte, kStart, kEnd int, vStart int, key string, f compiledRespField, seen *uint64, begin int) int {
	if f.bit == 0 {
		vEnd := helper.ValidJSONValueEnd(b, vStart)
		if vEnd < 0 {
			return -1
		}
		w.recordField(key)
		return vEnd
	}
	if *seen&f.bit != 0 {
		return helper.ValidJSONValueEnd(b, vStart)
	}
	*seen |= f.bit
	mark := len(w.buf)
	if mark > begin {
		w.buf = append(w.buf, ',')
	}
	w.buf = append(w.buf, b[kStart:kEnd]...)
	w.buf = append(w.buf, ':')
	vEnd, ok := w.writeFieldValueV(b, vStart, f, key)
	if vEnd < 0 {
		return -1
	}
	if !ok {
		w.buf = w.buf[:mark]
		w.recordField(key)
	}
	return vEnd
}

func (w *responseWriter) writeObjectV(b []byte, objStart int, schema *compiledRespSchema, withEcho bool) int {
	if objStart >= len(b) || b[objStart] != '{' {
		return -1
	}
	p := helper.SkipJSONWS(b, objStart+1)
	if p >= len(b) {
		return -1
	}
	w.buf = append(w.buf, '{')
	begin := len(w.buf)
	if b[p] == '}' {
		if withEcho && w.echo != nil && len(w.echo.members) > 0 {
			w.buf = append(w.buf, w.echo.members...)
		}
		w.buf = append(w.buf, '}')
		return p + 1
	}
	var seen uint64
	for {
		if b[p] != '"' {
			return -1
		}
		kStart := p
		kEnd, kEsc := helper.ValidJSONStringEnd(b, p)
		if kEnd < 0 {
			return -1
		}
		p = helper.SkipJSONWS(b, kEnd)
		if p >= len(b) || b[p] != ':' {
			return -1
		}
		vStart := helper.SkipJSONWS(b, p+1)
		if vStart >= len(b) {
			return -1
		}
		key := helper.JSONStringValue(b, kStart, kEnd, kEsc)
		vEnd := w.writeMemberV(b, kStart, kEnd, vStart, key, schema.fields[key], &seen, begin)
		if vEnd < 0 {
			return -1
		}
		p = helper.SkipJSONWS(b, vEnd)
		if p >= len(b) {
			return -1
		}
		if b[p] == ',' {
			p = helper.SkipJSONWS(b, p+1)
			if p >= len(b) {
				return -1
			}
			continue
		}
		if b[p] == '}' {
			if withEcho && w.echo != nil && len(w.echo.members) > 0 {
				if len(w.buf) > begin {
					w.buf = append(w.buf, ',')
				}
				w.buf = append(w.buf, w.echo.members...)
			}
			w.buf = append(w.buf, '}')
			return p + 1
		}
		return -1
	}
}

func SanitizeResponsesResponse(payload []byte, echo *ResponsesEchoFields, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	return sanitizeResponseRoot(payload, "response", echo, audit)
}
func SanitizeResponsesCompactionResponse(payload []byte, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	return sanitizeResponseRoot(payload, "compact", nil, audit)
}
func SanitizeResponsesEvent(payload []byte, echo *ResponsesEchoFields, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	return publicStreamError(nil, sanitizeResponseRoot(payload, "event", echo, audit))
}

func sanitizeResponseRoot(payload []byte, kind string, echo *ResponsesEchoFields, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	rootStart := helper.SkipJSONWS(payload, 0)
	if rootStart >= len(payload) || payload[rootStart] != '{' {
		return payload
	}
	echoExtra := 0
	if echo != nil && len(echo.members) > 0 {
		echoExtra = len(echo.members) + 1
	}

	if kind == "event" {
		// Fast single-pass path when "type" is the first key (99.9% of SSE frames).
		p := helper.SkipJSONWS(payload, rootStart+1)
		if p >= len(payload) {
			return payload
		}
		if b := payload; b[p] == '"' {
			kStart := p
			kEnd, kEsc := helper.ValidJSONStringEnd(b, p)
			if kEnd < 0 {
				return payload
			}
			if helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "type") {
				cp := helper.SkipJSONWS(b, kEnd)
				if cp >= len(b) || b[cp] != ':' {
					return payload
				}
				vStart := helper.SkipJSONWS(b, cp+1)
				if vStart < len(b) && b[vStart] == '"' {
					vEnd, vEsc := helper.ValidJSONStringEnd(b, vStart)
					if vEnd < 0 {
						return payload
					}
					eventName := helper.JSONStringValue(b, vStart, vEnd, vEsc)
					if allowedEvents[eventName] {
						schema := compiledEventSchema
						if eventName == "error" || eventName == "response.error" {
							schema = compiledErrorEvent
						}
						typeField := schema.fields["type"]
						seen := typeField.bit
						prefixEnd := vEnd
						var w *responseWriter
						sawItem := false
						sawItemID := false
						isKeepAlive := false

						np := helper.SkipJSONWS(b, vEnd)
						for np < len(b) {
							if b[np] == '}' {
								if helper.SkipJSONWS(b, np+1) != len(b) {
									return payload
								}
								if isKeepAlive {
									audit.AddDroppedFrame("SSE-Keep-Alive")
									return nil
								}
								if w == nil {
									return payload
								}
								w.flushAudits()
								w.buf = append(w.buf, '}')
								return w.buf
							}
							if b[np] != ',' {
								return payload
							}
							np = helper.SkipJSONWS(b, np+1)
							if np >= len(b) || b[np] != '"' {
								return payload
							}
							mkStart := np
							mkEnd, mkEsc := helper.ValidJSONStringEnd(b, np)
							if mkEnd < 0 {
								return payload
							}
							np = helper.SkipJSONWS(b, mkEnd)
							if np >= len(b) || b[np] != ':' {
								return payload
							}
							mvStart := helper.SkipJSONWS(b, np+1)
							if mvStart >= len(b) {
								return payload
							}
							key := helper.JSONStringValue(b, mkStart, mkEnd, mkEsc)
							if !sawItemID && key == "item_id" {
								sawItemID = true
								if b[mvStart] == '"' {
									mvEnd, mvEsc := helper.ValidJSONStringEnd(b, mvStart)
									if mvEnd < 0 {
										return payload
									}
									if helper.JSONStringValue(b, mvStart, mvEnd, mvEsc) == "SSE-Keep-Alive" {
										isKeepAlive = true
									}
									f := schema.fields[key]
									if w == nil && f.bit != 0 && f.kind == rkScalar && seen&f.bit == 0 {
										seen |= f.bit
										prefixEnd = mvEnd
										np = helper.SkipJSONWS(b, mvEnd)
										continue
									}
								}
							}
							if !sawItem && key == "item" {
								sawItem = true
								if b[mvStart] == '{' {
									itemType, ok := extractFirstTypeFieldSafe(b, mvStart)
									if !ok {
										return payload
									}
									if compiledItemSchemas[itemType] == nil {
										if !helper.ValidJSONBytes(b) {
											return payload
										}
										if isKeepAlive {
											audit.AddDroppedFrame("SSE-Keep-Alive")
											return nil
										}
										// Ensure no later item_id == SSE-Keep-Alive overrides drop reason.
										if !sawItemID && bytes.Contains(b[mvStart:], []byte("SSE-Keep-Alive")) {
											break
										}
										audit.AddDroppedItemType(itemType)
										audit.AddDroppedFrame(eventName)
										return nil
									}
								}
							}
							f := schema.fields[key]
							if w == nil {
								c := b[mvStart]
								if f.bit != 0 && f.kind == rkScalar && seen&f.bit == 0 && c != '{' && c != '[' {
									var mvEnd int
									switch c {
									case '"':
										mvEnd, _ = helper.ValidJSONStringEnd(b, mvStart)
									case 't':
										if mvStart+4 <= len(b) && b[mvStart+1] == 'r' && b[mvStart+2] == 'u' && b[mvStart+3] == 'e' {
											mvEnd = mvStart + 4
										} else {
											return payload
										}
									case 'f':
										if mvStart+5 <= len(b) && b[mvStart+1] == 'a' && b[mvStart+2] == 'l' && b[mvStart+3] == 's' && b[mvStart+4] == 'e' {
											mvEnd = mvStart + 5
										} else {
											return payload
										}
									case 'n':
										if mvStart+4 <= len(b) && b[mvStart+1] == 'u' && b[mvStart+2] == 'l' && b[mvStart+3] == 'l' {
											mvEnd = mvStart + 4
										} else {
											return payload
										}
									default:
										mvEnd = helper.ValidJSONNumberEnd(b, mvStart)
									}
									if mvEnd < 0 {
										return payload
									}
									seen |= f.bit
									prefixEnd = mvEnd
									np = helper.SkipJSONWS(b, mvEnd)
									continue
								}
								w = &responseWriter{
									buf:      make([]byte, 0, len(b)+echoExtra),
									echo:     echo,
									audit:    audit,
									deferred: audit != nil,
								}
								w.audits = w.auditBuf[:0]
								w.buf = append(w.buf, b[rootStart:prefixEnd]...)
							}
							mvEnd := w.writeMemberV(b, mkStart, mkEnd, mvStart, key, f, &seen, 1)
							if mvEnd < 0 {
								return payload
							}
							np = helper.SkipJSONWS(b, mvEnd)
						}
						// Reached EOF without closing '}' or broke out for rare edge case.
						if np >= len(b) {
							return payload
						}
					}
				}
			}
		}

		// General fallback for events where "type" is not first, not a string, or not in allowedEvents.
		return sanitizeEventGeneral(payload, rootStart, echo, echoExtra, audit)
	}

	schema := compiledResponseRoot
	withEcho := true
	if kind == "compact" {
		schema = compiledCompactRoot
		withEcho = false
	}
	capHint := len(payload)
	if withEcho {
		capHint += echoExtra
	}
	w := responseWriter{
		buf:      make([]byte, 0, capHint),
		echo:     echo,
		audit:    audit,
		deferred: audit != nil,
	}
	w.audits = w.auditBuf[:0]
	end := w.writeObjectV(payload, rootStart, schema, withEcho)
	if end < 0 || helper.SkipJSONWS(payload, end) != len(payload) {
		return payload
	}
	w.flushAudits()
	return w.buf
}

func sanitizeEventGeneral(payload []byte, rootStart int, echo *ResponsesEchoFields, echoExtra int, audit *relaycommon.ResponsesSanitizeAudit) []byte {
	if !helper.ValidJSONBytes(payload) {
		return payload
	}
	var memArr [24]respMember
	members := memArr[:0]
	var sawType, sawItemID bool
	var eventName, itemID string
	headersStart := -1

	p := helper.SkipJSONWS(payload, rootStart+1)
	if p < len(payload) && payload[p] != '}' {
		for {
			kStart := p
			kEnd, kEsc := helper.ScanJSONStringEnd(payload, p)
			p = helper.SkipJSONWS(payload, kEnd)
			vStart := helper.SkipJSONWS(payload, p+1)
			vEnd := helper.SkipJSONValue(payload, vStart)
			members = append(members, respMember{kStart: kStart, kEnd: kEnd, vStart: vStart, vEnd: vEnd, kEsc: kEsc})
			if !sawType && helper.JSONKeyEquals(payload, kStart, kEnd, kEsc, "type") {
				sawType = true
				switch payload[vStart] {
				case '"':
					hasEsc := bytes.IndexByte(payload[vStart+1:vEnd-1], '\\') >= 0
					eventName = helper.JSONStringValue(payload, vStart, vEnd, hasEsc)
				case 'n':
					eventName = ""
				default:
					eventName = helper.BytesToStringRO(payload[vStart:vEnd])
				}
			} else if !sawItemID && helper.JSONKeyEquals(payload, kStart, kEnd, kEsc, "item_id") {
				sawItemID = true
				if payload[vStart] == '"' {
					hasEsc := bytes.IndexByte(payload[vStart+1:vEnd-1], '\\') >= 0
					itemID = helper.JSONStringValue(payload, vStart, vEnd, hasEsc)
				}
			} else if headersStart < 0 && helper.JSONKeyEquals(payload, kStart, kEnd, kEsc, "headers") {
				headersStart = vStart
			}
			p = helper.SkipJSONWS(payload, vEnd)
			if payload[p] == ',' {
				p = helper.SkipJSONWS(payload, p+1)
				continue
			}
			break
		}
	}

	if itemID == "SSE-Keep-Alive" {
		audit.AddDroppedFrame("SSE-Keep-Alive")
		return nil
	}
	if !allowedEvents[eventName] {
		if eventName == "codex.response.metadata" && echo != nil && echo.codexTurnState && headersStart >= 0 && payload[headersStart] == '{' {
			hasTurnState := false
			_, _ = helper.JSONObjectEach(payload, headersStart, func(hkStart, hkEnd int, hkEsc bool, hvStart, hvEnd int) bool {
				if helper.JSONKeyEquals(payload, hkStart, hkEnd, hkEsc, "x-codex-turn-state") {
					if payload[hvStart] == '"' {
						hasEsc := bytes.IndexByte(payload[hvStart+1:hvEnd-1], '\\') >= 0
						hasTurnState = helper.JSONStringValue(payload, hvStart, hvEnd, hasEsc) != ""
					}
					return false
				}
				return true
			})
			if hasTurnState {
				w := responseWriter{buf: make([]byte, 0, len(payload)), audit: audit}
				w.writeObjectV(payload, rootStart, compiledCodexMetadata, false)
				return w.buf
			}
		}
		audit.AddDroppedFrame(eventName)
		return nil
	}

	schema := compiledEventSchema
	if eventName == "error" || eventName == "response.error" {
		schema = compiledErrorEvent
	}

	var w *responseWriter
	prefixEnd := rootStart + 1
	var seen uint64
	var sawItem bool

	for _, m := range members {
		key := helper.JSONStringValue(payload, m.kStart, m.kEnd, m.kEsc)
		if key == "item" && !sawItem {
			sawItem = true
			if payload[m.vStart] == '{' {
				itemType := extractFirstTypeField(payload, m.vStart)
				if compiledItemSchemas[itemType] == nil {
					audit.AddDroppedItemType(itemType)
					audit.AddDroppedFrame(eventName)
					return nil
				}
			}
		}
		f := schema.fields[key]
		if w == nil {
			c := payload[m.vStart]
			if f.bit != 0 && f.kind == rkScalar && seen&f.bit == 0 && c != '{' && c != '[' {
				seen |= f.bit
				prefixEnd = m.vEnd
				continue
			}
			w = &responseWriter{
				buf:   make([]byte, 0, len(payload)+echoExtra),
				echo:  echo,
				audit: audit,
			}
			w.buf = append(w.buf, payload[rootStart:prefixEnd]...)
		}
		w.writeMemberV(payload, m.kStart, m.kEnd, m.vStart, key, f, &seen, 1)
	}
	if w == nil {
		return payload
	}
	w.buf = append(w.buf, '}')
	return w.buf
}
