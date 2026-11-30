package helper

import (
	"bytes"
	"maps"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// A nil child denotes a token count, an empty child a nullable string,
// and a non-empty child a detail object.
type usageSchema map[string]usageSchema

var writeDurations = usageSchema{"ttl_30m_tokens": nil, "ttl_12h_tokens": nil}
var responsesUsage = usageSchema{
	"input_tokens": nil, "output_tokens": nil, "total_tokens": nil,
	"input_tokens_details":  {"cached_tokens": nil, "cache_write_tokens": nil, "cache_creation_input_tokens": nil, "cached_creation_tokens": nil, "cache_write_tokens_details": writeDurations},
	"output_tokens_details": {"reasoning_tokens": nil},
}
var chatUsage = usageSchema{
	"prompt_tokens": nil, "completion_tokens": nil, "total_tokens": nil,
	"prompt_tokens_details":     {"cached_tokens": nil, "text_tokens": nil, "audio_tokens": nil, "image_tokens": nil, "cache_write_tokens": nil, "cache_creation_input_tokens": nil, "cached_creation_tokens": nil, "cache_write_tokens_details": writeDurations, "cached_tokens_details": {"text_tokens": nil, "audio_tokens": nil, "image_tokens": nil}},
	"completion_tokens_details": {"text_tokens": nil, "audio_tokens": nil, "image_tokens": nil, "reasoning_tokens": nil, "accepted_prediction_tokens": nil, "rejected_prediction_tokens": nil},
}

var compatibleChatUsage = func() usageSchema {
	schema := maps.Clone(chatUsage)
	schema["prompt_cache_hit_tokens"] = nil
	schema["prompt_cache_miss_tokens"] = nil
	return schema
}()

// SanitizeCompatibleChatUsage changes only usage objects that lose fields.
// Walk every occurrence so duplicate usage keys cannot bypass the allow-list.
func SanitizeCompatibleChatUsage(payload []byte, drop func(string)) []byte {
	if !gjson.ValidBytes(payload) {
		return payload
	}
	var out []byte
	start := 0
	gjson.ParseBytes(payload).ForEach(func(k, v gjson.Result) bool {
		if k.String() != "usage" || !v.IsObject() {
			return true
		}
		changed := false
		clean := rebuildUsage(v, compatibleChatUsage, func(name string) {
			changed = true
			if drop != nil {
				drop(name)
			}
		})
		if changed {
			out = append(out, payload[start:v.Index]...)
			out = append(out, clean...)
			start = v.Index + len(v.Raw)
		}
		return true
	})
	if out == nil {
		return payload
	}
	return append(out, payload[start:]...)
}

func rebuildUsage(obj gjson.Result, schema usageSchema, drop func(string)) []byte {
	return rebuildUsageFields(obj, schema, nil, "", drop)
}

func rebuildUsageFields(obj gjson.Result, schema usageSchema, nullable map[string]bool, prefix string, drop func(string)) []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	seen := make(map[string]bool)
	obj.ForEach(func(k, v gjson.Result) bool {
		name := k.String()
		child, ok := schema[name]
		isNull := v.Type == gjson.Null && nullable[name]
		if !ok || !isNull && ((child == nil && v.Type != gjson.Number) ||
			(child != nil && len(child) == 0 && v.Type != gjson.String && v.Type != gjson.Null) ||
			(len(child) > 0 && !v.IsObject())) {
			if drop != nil {
				drop(prefix + name)
			}
			if ok {
				seen[name] = true
			}
			return true
		}
		if seen[name] {
			return true
		}
		seen[name] = true
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		b.WriteString(k.Raw)
		b.WriteByte(':')
		if len(child) == 0 || isNull {
			b.WriteString(v.Raw)
		} else {
			childPrefix := ""
			if prefix != "" {
				childPrefix = prefix + name + "."
			}
			b.Write(rebuildUsageFields(v, child, nil, childPrefix, drop))
		}
		return true
	})
	b.WriteByte('}')
	return b.Bytes()
}

// RebuildResponsesUsage accepts an already parsed usage object so a response
// writer can collect dropped names without scanning the object again.
func RebuildResponsesUsage(obj gjson.Result, drop func(string)) []byte {
	return rebuildUsage(obj, responsesUsage, drop)
}
func SanitizeResponsesUsageObject(raw []byte) []byte {
	obj := gjson.ParseBytes(raw)
	if !obj.IsObject() || !gjson.ValidBytes(raw) {
		return raw
	}
	return RebuildResponsesUsage(obj, nil)
}
func SanitizeResponsesUsageAt(payload []byte, path string) []byte {
	return sanitizeUsageAt(payload, path, responsesUsage)
}
func SanitizeChatUsageBytes(payload []byte) []byte {
	return sanitizeUsageAt(payload, "usage", chatUsage)
}
func sanitizeUsageAt(payload []byte, path string, schema usageSchema) []byte {
	return sanitizeUsageAtAudit(payload, path, schema, nil)
}
func sanitizeUsageAtAudit(payload []byte, path string, schema usageSchema, drop func(string)) []byte {
	return sanitizeUsageAtWith(payload, path, func(obj gjson.Result) []byte { return rebuildUsage(obj, schema, drop) }, drop)
}

func sanitizeUsageAtWith(payload []byte, path string, rebuild func(gjson.Result) []byte, drop func(string)) []byte {
	if !gjson.ValidBytes(payload) {
		return payload
	}
	root := gjson.ParseBytes(payload)
	rewritten, ok := rewriteUsageMember(root, path, rebuild, drop)
	if !ok {
		return payload
	}
	// Keep the bytes around the root object. gjson's root Raw runs to the end
	// of the payload, so trailing whitespace is recovered from its tail.
	raw := root.Raw
	end := len(raw)
	for end > 0 && raw[end-1] <= ' ' {
		end--
	}
	out := make([]byte, 0, root.Index+len(rewritten)+len(raw)-end)
	out = append(out, payload[:root.Index]...)
	out = append(out, rewritten...)
	return append(out, raw[end:]...)
}

// rewriteUsageMember rebuilds the parent object with the member at path
// rebuilt from the allow-list. The first occurrence wins and later duplicates
// are dropped, so a last-key-wins client cannot read an unsanitized copy. A
// null member stays null; a member of the wrong type is omitted.
func rewriteUsageMember(obj gjson.Result, path string, rebuild func(gjson.Result) []byte, drop func(string)) ([]byte, bool) {
	if !obj.IsObject() {
		return nil, false
	}
	key, rest, nested := strings.Cut(path, ".")
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	matched := false
	abort := false
	parentCount := -1
	obj.ForEach(func(k, v gjson.Result) bool {
		if k.String() != key {
			writeUsageMember(&b, &first, k.Raw, v.Raw)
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
		case v.Type == gjson.Null:
			// A null member is the upstream's real state; keep it.
			writeUsageMember(&b, &first, k.Raw, "null")
		case !v.IsObject():
			// Type errors are omitted rather than forwarded.
			if drop != nil {
				drop(key)
			}
		case nested:
			inner, ok := rewriteUsageMember(v, rest, rebuild, drop)
			if !ok {
				// Nothing to rewrite under a single parent: keep the payload
				// byte-for-byte. A duplicate parent still has to be dropped.
				if parentCount < 0 {
					parentCount = countUsageKey(obj, key)
				}
				if parentCount <= 1 {
					abort = true
					return false
				}
				inner = []byte(v.Raw)
			}
			writeUsageMember(&b, &first, k.Raw, string(inner))
		default:
			writeUsageMember(&b, &first, k.Raw, string(rebuild(v)))
		}
		return true
	})
	if abort || !matched {
		return nil, false
	}
	b.WriteByte('}')
	return b.Bytes(), true
}

func countUsageKey(obj gjson.Result, key string) int {
	count := 0
	obj.ForEach(func(k, _ gjson.Result) bool {
		if k.String() == key {
			count++
		}
		return true
	})
	return count
}

func writeUsageMember(b *bytes.Buffer, first *bool, key, value string) {
	if !*first {
		b.WriteByte(',')
	}
	*first = false
	b.WriteString(key)
	b.WriteByte(':')
	b.WriteString(value)
}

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

// SanitizeClaudeUsageBytes projects only the customer's serialized usage.
// The original DTO and billing snapshots remain available for settlement.
func SanitizeClaudeUsageBytes(payload []byte, drop func(string)) []byte {
	return SanitizeClaudeUsageAt(payload, "usage", false, drop)
}

// RebuildClaudeUsage uses the stable response schema for both native and
// converted messages, preserving documented nullable members and raw numbers.
func RebuildClaudeUsage(obj gjson.Result, delta bool, drop func(string)) []byte {
	schema := claudeUsage
	nullable := map[string]bool{"cache_creation": true, "cache_creation_input_tokens": true, "cache_read_input_tokens": true, "output_tokens_details": true, "server_tool_use": true}
	if delta {
		schema = claudeDeltaUsage
		nullable["input_tokens"] = true
	}
	return rebuildUsageFields(obj, schema, nullable, "usage.", drop)
}

func SanitizeClaudeUsageAt(payload []byte, path string, delta bool, drop func(string)) []byte {
	return sanitizeUsageAtWith(payload, path, func(obj gjson.Result) []byte { return RebuildClaudeUsage(obj, delta, drop) }, drop)
}

// ClaudeUsageForClient applies the appropriate public usage schema after
// settlement data has been captured. It never mutates the original DTO.
func ClaudeUsageForClient(c *gin.Context, payload []byte) []byte {
	drop := relaycommon.GetClaudeSanitizeAudit(c).AddDroppedField
	if gjson.GetBytes(payload, "type").String() == "message_start" {
		return SanitizeClaudeUsageAt(payload, "message.usage", false, drop)
	}
	return SanitizeClaudeUsageAt(payload, "usage", gjson.GetBytes(payload, "type").String() == "message_delta", drop)
}
