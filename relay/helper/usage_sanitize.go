package helper

import (
	"bytes"
	"maps"
	"strings"
	"unsafe"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// A nil child denotes a token count, an empty child a nullable string,
// and a non-empty child a detail object.
type usageSchema map[string]usageSchema

var responsesUsage = usageSchema{
	"input_tokens": nil, "output_tokens": nil, "total_tokens": nil,
	"input_tokens_details":  {"cached_tokens": nil},
	"output_tokens_details": {"reasoning_tokens": nil},
}
var chatUsage = usageSchema{
	"prompt_tokens": nil, "completion_tokens": nil, "total_tokens": nil,
	"prompt_tokens_details":     {"cached_tokens": nil, "text_tokens": nil, "audio_tokens": nil, "image_tokens": nil, "cached_tokens_details": {"text_tokens": nil, "audio_tokens": nil, "image_tokens": nil}},
	"completion_tokens_details": {"text_tokens": nil, "audio_tokens": nil, "image_tokens": nil, "reasoning_tokens": nil, "accepted_prediction_tokens": nil, "rejected_prediction_tokens": nil},
}

var compatibleChatUsage = func() usageSchema {
	schema := maps.Clone(chatUsage)
	schema["prompt_cache_hit_tokens"] = nil
	schema["prompt_cache_miss_tokens"] = nil
	return schema
}()

// Claude uses the stable Message.usage schema. An empty (non-nil) child
// denotes a nullable string; nil denotes a numeric count.
var claudeUsage = usageSchema{
	"input_tokens": nil, "output_tokens": nil,
	"output_tokens_details":       {"thinking_tokens": nil},
	"cache_creation_input_tokens": nil, "cache_read_input_tokens": nil,
	"cache_creation":  {"ephemeral_5m_input_tokens": nil, "ephemeral_1h_input_tokens": nil},
	"server_tool_use": {"web_fetch_requests": nil, "web_search_requests": nil},
	"inference_geo":   {}, "service_tier": {}, "speed": {},
}
var claudeDeltaUsage = usageSchema{
	"input_tokens": nil, "output_tokens": nil,
	"output_tokens_details":       {"thinking_tokens": nil},
	"cache_creation_input_tokens": nil, "cache_read_input_tokens": nil,
	"server_tool_use": {"web_fetch_requests": nil, "web_search_requests": nil},
}

type usageFieldKind uint8

const (
	usageFieldNumber usageFieldKind = iota
	usageFieldNullableString
	usageFieldObject
)

type compiledUsageField struct {
	bit      uint64
	kind     usageFieldKind
	nullable bool
	child    *compiledUsageSchema
}

type compiledUsageSchema struct {
	fields map[string]compiledUsageField
}

func compileUsageSchema(schema usageSchema, nullable map[string]bool) *compiledUsageSchema {
	c := &compiledUsageSchema{fields: make(map[string]compiledUsageField, len(schema))}
	var idx uint
	for name, child := range schema {
		f := compiledUsageField{
			bit:      1 << idx,
			nullable: nullable[name],
		}
		idx++
		switch {
		case child == nil:
			f.kind = usageFieldNumber
		case len(child) == 0:
			f.kind = usageFieldNullableString
		default:
			f.kind = usageFieldObject
			f.child = compileUsageSchema(child, nil)
		}
		c.fields[name] = f
	}
	return c
}

var (
	responsesUsageCompiled      = compileUsageSchema(responsesUsage, nil)
	chatUsageCompiled           = compileUsageSchema(chatUsage, nil)
	compatibleChatUsageCompiled = compileUsageSchema(compatibleChatUsage, nil)
	claudeUsageCompiled         = compileUsageSchema(claudeUsage, map[string]bool{
		"cache_creation": true, "cache_creation_input_tokens": true, "cache_read_input_tokens": true,
		"output_tokens_details": true, "server_tool_use": true,
	})
	claudeDeltaUsageCompiled = compileUsageSchema(claudeDeltaUsage, map[string]bool{
		"input_tokens": true, "cache_creation": true, "cache_creation_input_tokens": true,
		"cache_read_input_tokens": true, "output_tokens_details": true, "server_tool_use": true,
	})
	kwResponse = []byte("response")
)

// SanitizeCompatibleChatUsage changes only usage objects that lose fields.
// Walk every occurrence so duplicate usage keys cannot bypass the allow-list.
func SanitizeCompatibleChatUsage(payload []byte, drop func(string)) []byte {
	if !bytes.Contains(payload, kwUsage) && !bytes.Contains(payload, kwEscU) {
		return payload
	}
	start := skipJSONWS(payload, 0)
	if start >= len(payload) || payload[start] != '{' {
		return payload
	}
	// Duplicate parent keys need projection as well as duplicate usage fields.
	if (bytes.Count(payload, kwUsage) > 1 || bytes.Contains(payload, kwEscU)) && countUsageKeyBytes(payload, start, "usage") > 1 {
		return sanitizeUsageAtCompiled(payload, "usage", compatibleChatUsageCompiled, "", drop)
	}
	// Quick structural check: if there is no top-level "usage" object at all,
	// return payload without running full JSON validation.
	hasUsageObj := false
	objEnd, ok := jsonObjectEach(payload, start, func(kStart, kEnd int, kEsc bool, vStart, _ int) bool {
		if payload[vStart] == '{' && jsonKeyEquals(payload, kStart, kEnd, kEsc, "usage") {
			hasUsageObj = true
			return false
		}
		return true
	})
	if !ok || !hasUsageObj || (objEnd >= 0 && skipJSONWS(payload, objEnd) != len(payload)) {
		return payload
	}
	if !gjson.ValidBytes(payload) {
		return payload
	}

	var out []byte
	pos := 0
	var scratch []byte
	_, _ = jsonObjectEach(payload, start, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if payload[vStart] != '{' || !jsonKeyEquals(payload, kStart, kEnd, kEsc, "usage") {
			return true
		}
		changed := false
		scratch = appendRebuiltUsage(scratch[:0], payload, vStart, compatibleChatUsageCompiled, "", func(name string) {
			changed = true
			if drop != nil {
				drop(name)
			}
		})
		if changed {
			if out == nil {
				out = make([]byte, 0, len(payload))
			}
			out = append(out, payload[pos:vStart]...)
			out = append(out, scratch...)
			pos = vEnd
		}
		return true
	})
	if out == nil {
		return payload
	}
	return append(out, payload[pos:]...)
}

func appendRebuiltUsage(dst, b []byte, objStart int, schema *compiledUsageSchema, prefix string, drop func(string)) []byte {
	dst = append(dst, '{')
	begin := len(dst)
	var seen uint64
	_, _ = jsonObjectEach(b, objStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		name := jsonStringValue(b, kStart, kEnd, kEsc)
		f, ok := schema.fields[name]
		isNull := isJSONNull(b, vStart, vEnd)
		allowedNull := isNull && f.nullable
		if !ok || !allowedNull && ((f.kind == usageFieldNumber && !isJSONNumberStart(b[vStart])) ||
			(f.kind == usageFieldNullableString && b[vStart] != '"' && !isNull) ||
			(f.kind == usageFieldObject && b[vStart] != '{')) {
			if drop != nil {
				drop(prefix + string(name))
			}
			if ok {
				seen |= f.bit
			}
			return true
		}
		if seen&f.bit != 0 {
			if drop != nil {
				drop(prefix + name)
			}
			return true
		}
		seen |= f.bit
		if len(dst) > begin {
			dst = append(dst, ',')
		}
		dst = append(dst, b[kStart:kEnd]...)
		dst = append(dst, ':')
		if f.kind != usageFieldObject || allowedNull {
			dst = append(dst, b[vStart:vEnd]...)
		} else {
			childPrefix := ""
			if prefix != "" {
				childPrefix = prefix + string(name) + "."
			}
			dst = appendRebuiltUsage(dst, b, vStart, f.child, childPrefix, drop)
		}
		return true
	})
	dst = append(dst, '}')
	return dst
}

// AppendResponsesUsageBytes appends the allow-listed Responses usage object
// starting at b[objStart] == '{' directly into dst.
func AppendResponsesUsageBytes(dst, b []byte, objStart int, drop func(string)) []byte {
	return appendRebuiltUsage(dst, b, objStart, responsesUsageCompiled, "", drop)
}

// AppendResponsesUsageValidated validates and appends the allow-listed
// Responses usage object at b[objStart] == '{' in a single pass, returning the
// updated dst and the byte offset immediately after '}', or -1 if invalid JSON.
func AppendResponsesUsageValidated(dst, b []byte, objStart int, drop func(string)) ([]byte, int) {
	return appendRebuiltUsageValidated(dst, b, objStart, responsesUsageCompiled, "", drop)
}

// AppendClaudeUsageBytes appends the allow-listed Claude usage object starting
// at b[objStart] == '{' directly into dst.
func AppendClaudeUsageBytes(dst, b []byte, objStart int, delta bool, drop func(string)) []byte {
	schema := claudeUsageCompiled
	if delta {
		schema = claudeDeltaUsageCompiled
	}
	return appendRebuiltUsage(dst, b, objStart, schema, "usage.", drop)
}

// AppendClaudeUsageValidated validates and appends the allow-listed Claude
// usage object at b[objStart] == '{' in a single pass.
func AppendClaudeUsageValidated(dst, b []byte, objStart int, delta bool, drop func(string)) ([]byte, int) {
	schema := claudeUsageCompiled
	if delta {
		schema = claudeDeltaUsageCompiled
	}
	return appendRebuiltUsageValidated(dst, b, objStart, schema, "usage.", drop)
}

func appendRebuiltUsageValidated(dst, b []byte, objStart int, schema *compiledUsageSchema, prefix string, drop func(string)) ([]byte, int) {
	if objStart >= len(b) || b[objStart] != '{' {
		return dst, -1
	}
	p := skipJSONWS(b, objStart+1)
	if p >= len(b) {
		return dst, -1
	}
	dst = append(dst, '{')
	if b[p] == '}' {
		dst = append(dst, '}')
		return dst, p + 1
	}
	begin := len(dst)
	var seen uint64
	for {
		if b[p] != '"' {
			return dst, -1
		}
		kStart := p
		kEnd, kEsc := validJSONStringEsc(b, p)
		if kEnd < 0 {
			return dst, -1
		}
		p = skipJSONWS(b, kEnd)
		if p >= len(b) || b[p] != ':' {
			return dst, -1
		}
		vStart := skipJSONWS(b, p+1)
		if vStart >= len(b) {
			return dst, -1
		}
		name := jsonStringValue(b, kStart, kEnd, kEsc)
		f, ok := schema.fields[name]
		c := b[vStart]

		var vEnd int
		isNull := false
		if c == 'n' {
			if vStart+4 <= len(b) && b[vStart+1] == 'u' && b[vStart+2] == 'l' && b[vStart+3] == 'l' {
				isNull = true
				vEnd = vStart + 4
			} else {
				return dst, -1
			}
		}

		allowedNull := isNull && f.nullable
		typeMismatch := !ok || (!allowedNull && ((f.kind == usageFieldNumber && !isJSONNumberStart(c)) ||
			(f.kind == usageFieldNullableString && c != '"' && !isNull) ||
			(f.kind == usageFieldObject && c != '{')))

		if typeMismatch {
			if !isNull {
				vEnd = validJSONValue(b, vStart, 0)
				if vEnd < 0 {
					return dst, -1
				}
			}
			if drop != nil {
				drop(prefix + string(name))
			}
			if ok {
				seen |= f.bit
			}
		} else if seen&f.bit != 0 {
			if drop != nil {
				drop(prefix + name)
			}
			if !isNull {
				vEnd = validJSONValue(b, vStart, 0)
				if vEnd < 0 {
					return dst, -1
				}
			}
		} else {
			seen |= f.bit
			if len(dst) > begin {
				dst = append(dst, ',')
			}
			dst = append(dst, b[kStart:kEnd]...)
			dst = append(dst, ':')
			if f.kind != usageFieldObject || allowedNull {
				if !isNull {
					if c == '"' {
						vEnd = validJSONString(b, vStart)
					} else {
						vEnd = validJSONNumber(b, vStart)
					}
					if vEnd < 0 {
						return dst, -1
					}
				}
				dst = append(dst, b[vStart:vEnd]...)
			} else {
				childPrefix := ""
				if prefix != "" {
					childPrefix = prefix + string(name) + "."
				}
				dst, vEnd = appendRebuiltUsageValidated(dst, b, vStart, f.child, childPrefix, drop)
				if vEnd < 0 {
					return dst, -1
				}
			}
		}

		p = skipJSONWS(b, vEnd)
		if p >= len(b) {
			return dst, -1
		}
		if b[p] == ',' {
			p = skipJSONWS(b, p+1)
			if p >= len(b) {
				return dst, -1
			}
			continue
		}
		if b[p] == '}' {
			dst = append(dst, '}')
			return dst, p + 1
		}
		return dst, -1
	}
}

func stringToBytesRO(s string) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

// RebuildResponsesUsage accepts an already parsed usage object so a response
// writer can collect dropped names without scanning the object again.
func RebuildResponsesUsage(obj gjson.Result, drop func(string)) []byte {
	raw := stringToBytesRO(obj.Raw)
	if len(raw) == 0 {
		return []byte("{}")
	}
	return appendRebuiltUsage(make([]byte, 0, len(raw)), raw, 0, responsesUsageCompiled, "", drop)
}

func SanitizeResponsesUsageObject(raw []byte) []byte {
	start := skipJSONWS(raw, 0)
	if start >= len(raw) || raw[start] != '{' || !gjson.ValidBytes(raw) {
		return raw
	}
	return appendRebuiltUsage(make([]byte, 0, len(raw)), raw, start, responsesUsageCompiled, "", nil)
}

func SanitizeResponsesUsageAt(payload []byte, path string) []byte {
	return sanitizeUsageAtCompiled(payload, path, responsesUsageCompiled, "", nil)
}

func SanitizeChatUsageBytes(payload []byte) []byte {
	return sanitizeUsageAtCompiled(payload, "usage", chatUsageCompiled, "", nil)
}

func keywordBytes(key string) []byte {
	switch key {
	case "usage":
		return kwUsage
	case "response":
		return kwResponse
	case "message":
		return kwMessage
	default:
		return []byte(key)
	}
}

func sanitizeUsageAtCompiled(payload []byte, path string, schema *compiledUsageSchema, prefix string, drop func(string)) []byte {
	key, rest, nested := strings.Cut(path, ".")
	keyB := keywordBytes(key)
	if !bytes.Contains(payload, keyB) && !bytes.Contains(payload, kwEscU) {
		return payload
	}
	if nested {
		restFirst, _, hasMore := strings.Cut(rest, ".")
		if !hasMore {
			restB := keywordBytes(restFirst)
			if !bytes.Contains(payload, restB) && !bytes.Contains(payload, kwEscU) && bytes.Count(payload, keyB) <= 1 {
				return payload
			}
		}
	}
	start := skipJSONWS(payload, 0)
	if start >= len(payload) || payload[start] != '{' {
		return payload
	}
	if !gjson.ValidBytes(payload) {
		return payload
	}
	end := len(payload)
	for end > start && (payload[end-1] == ' ' || payload[end-1] == '	' || payload[end-1] == '\n' || payload[end-1] == '\r') {
		end--
	}
	out := make([]byte, 0, len(payload))
	out = append(out, payload[:start]...)
	rewritten, ok := appendRewrittenUsageMember(out, payload, start, path, schema, prefix, drop)
	if !ok {
		return payload
	}
	return append(rewritten, payload[end:]...)
}

// appendRewrittenUsageMember appends the parent object with the member at path
// rebuilt from the allow-list. The first occurrence wins and later duplicates
// are dropped, so a last-key-wins client cannot read an unsanitized copy. A
// null member stays null; a member of the wrong type is omitted.
func appendRewrittenUsageMember(dst, b []byte, objStart int, path string, schema *compiledUsageSchema, prefix string, drop func(string)) ([]byte, bool) {
	if objStart >= len(b) || b[objStart] != '{' {
		return nil, false
	}
	key, rest, nested := strings.Cut(path, ".")
	dst = append(dst, '{')
	begin := len(dst)
	matched := false
	abort := false
	parentCount := -1
	_, _ = jsonObjectEach(b, objStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if !jsonKeyEquals(b, kStart, kEnd, kEsc, key) {
			if len(dst) > begin {
				dst = append(dst, ',')
			}
			dst = append(dst, b[kStart:kEnd]...)
			dst = append(dst, ':')
			dst = append(dst, b[vStart:vEnd]...)
			return true
		}
		if matched {
			if drop != nil {
				drop(key)
			}
			return true
		}
		matched = true
		switch {
		case isJSONNull(b, vStart, vEnd):
			// A null member is the upstream's real state; keep it.
			if len(dst) > begin {
				dst = append(dst, ',')
			}
			dst = append(dst, b[kStart:kEnd]...)
			dst = append(dst, ":null"...)
		case b[vStart] != '{':
			// Type errors are omitted rather than forwarded.
			if drop != nil {
				drop(key)
			}
		case nested:
			if len(dst) > begin {
				dst = append(dst, ',')
			}
			dst = append(dst, b[kStart:kEnd]...)
			dst = append(dst, ':')
			nextDst, ok := appendRewrittenUsageMember(dst, b, vStart, rest, schema, prefix, drop)
			if !ok {
				// Nothing to rewrite under a single parent: keep the payload
				// byte-for-byte. A duplicate parent still has to be dropped.
				if parentCount < 0 {
					parentCount = countUsageKeyBytes(b, objStart, key)
				}
				if parentCount <= 1 {
					abort = true
					return false
				}
				dst = append(dst, b[vStart:vEnd]...)
			} else {
				dst = nextDst
			}
		default:
			if len(dst) > begin {
				dst = append(dst, ',')
			}
			dst = append(dst, b[kStart:kEnd]...)
			dst = append(dst, ':')
			dst = appendRebuiltUsage(dst, b, vStart, schema, prefix, drop)
		}
		return true
	})
	if abort || !matched {
		return nil, false
	}
	dst = append(dst, '}')
	return dst, true
}

func countUsageKeyBytes(b []byte, objStart int, key string) int {
	count := 0
	_, _ = jsonObjectEach(b, objStart, func(kStart, kEnd int, kEsc bool, _, _ int) bool {
		if jsonKeyEquals(b, kStart, kEnd, kEsc, key) {
			count++
		}
		return true
	})
	return count
}

// SanitizeClaudeUsageBytes projects only the customer's serialized usage.
// The original DTO and billing snapshots remain available for settlement.
func SanitizeClaudeUsageBytes(payload []byte, drop func(string)) []byte {
	return SanitizeClaudeUsageAt(payload, "usage", false, drop)
}

// RebuildClaudeUsage uses the stable response schema for both native and
// converted messages, preserving documented nullable members and raw numbers.
func RebuildClaudeUsage(obj gjson.Result, delta bool, drop func(string)) []byte {
	raw := stringToBytesRO(obj.Raw)
	if len(raw) == 0 {
		return []byte("{}")
	}
	return AppendClaudeUsageBytes(make([]byte, 0, len(raw)), raw, 0, delta, drop)
}

func SanitizeClaudeUsageAt(payload []byte, path string, delta bool, drop func(string)) []byte {
	schema := claudeUsageCompiled
	if delta {
		schema = claudeDeltaUsageCompiled
	}
	return sanitizeUsageAtCompiled(payload, path, schema, "usage.", drop)
}

func sanitizeAmbiguousClaudeEnvelope(payload []byte) []byte {
	payload = normalizeClaudeIDs(payload, true)
	payload = SanitizeClaudeUsageAt(payload, "message.usage", false, nil)
	return SanitizeClaudeUsageAt(payload, "usage", gjson.GetBytes(payload, "type").String() == "message_delta", nil)
}

// ClaudeUsageForClient applies the appropriate public usage schema after
// settlement data has been captured. It never mutates the original DTO.
func ClaudeUsageForClient(c *gin.Context, payload []byte) []byte {
	payload, ambiguous := canonicalClaudeType(payload)
	if ambiguous {
		return sanitizeAmbiguousClaudeEnvelope(payload)
	}
	if !bytes.Contains(payload, kwUsage) && !bytes.Contains(payload, kwMessage) && !bytes.Contains(payload, kwEscU) {
		return payload
	}
	start := skipJSONWS(payload, 0)
	if start >= len(payload) || payload[start] != '{' {
		return payload
	}

	var eventType string
	hasUsage := false
	hasMessage := false
	_, _ = jsonObjectEach(payload, start, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if eventType == "" && jsonKeyEquals(payload, kStart, kEnd, kEsc, "type") {
			if payload[vStart] == '"' {
				hasEsc := bytes.IndexByte(payload[vStart+1:vEnd-1], '\\') >= 0
				eventType = jsonStringValue(payload, vStart, vEnd, hasEsc)
			}
			return true
		}
		if !hasUsage && jsonKeyEquals(payload, kStart, kEnd, kEsc, "usage") {
			hasUsage = true
		} else if !hasMessage && jsonKeyEquals(payload, kStart, kEnd, kEsc, "message") {
			hasMessage = true
		}
		return true
	})

	if eventType == "message" || eventType == "message_start" {
		payload = normalizeClaudeIDs(payload, false)
	}
	if eventType == "message_start" {
		if !hasMessage {
			return payload
		}
		var drop func(string)
		if c != nil {
			drop = func(name string) { relaycommon.GetClaudeSanitizeAudit(c).AddDroppedField(name) }
		}
		return sanitizeUsageAtCompiled(payload, "message.usage", claudeUsageCompiled, "usage.", drop)
	}
	if !hasUsage {
		return payload
	}
	schema := claudeUsageCompiled
	if eventType == "message_delta" {
		schema = claudeDeltaUsageCompiled
	}
	var drop func(string)
	if c != nil {
		drop = func(name string) { relaycommon.GetClaudeSanitizeAudit(c).AddDroppedField(name) }
	}
	return sanitizeUsageAtCompiled(payload, "usage", schema, "usage.", drop)
}
