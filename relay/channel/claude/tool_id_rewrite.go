package claude

import (
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const claudeToolIDPrefix = "toolu_"

type claudeToolIDSite struct {
	path string
	id   string
}

// RewriteClaudeToolIDs gives every tool_use / tool_result block in
// messages[*].content[*] an ID that starts with "toolu_", for upstreams that
// refuse other prefixes. Only those two fields are edited in place, so every
// other byte (key order, numbers, escaping) reaches the upstream unchanged and
// identical histories keep producing identical bodies for prompt caching. The
// input is returned as-is when nothing needs rewriting or it is not valid JSON.
func RewriteClaudeToolIDs(raw []byte) []byte {
	if len(raw) == 0 || !gjson.ValidBytes(raw) {
		return raw
	}
	messages := gjson.GetBytes(raw, "messages")
	if !messages.IsArray() {
		return raw
	}

	reserved := make(map[string]struct{})
	var sites []claudeToolIDSite
	messages.ForEach(func(mi, message gjson.Result) bool {
		content := message.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(ci, block gjson.Result) bool {
			field := ""
			switch block.Get("type").String() {
			case "tool_use":
				field = "id"
			case "tool_result":
				field = "tool_use_id"
			default:
				return true
			}
			value := block.Get(field)
			if value.Type != gjson.String {
				return true
			}
			reserved[value.String()] = struct{}{}
			if !strings.HasPrefix(value.String(), claudeToolIDPrefix) {
				sites = append(sites, claudeToolIDSite{
					path: "messages." + strconv.FormatInt(mi.Int(), 10) + ".content." + strconv.FormatInt(ci.Int(), 10) + "." + field,
					id:   value.String(),
				})
			}
			return true
		})
		return true
	})
	if len(sites) == 0 {
		return raw
	}

	mapping := make(map[string]string, len(sites))
	out := raw
	for _, site := range sites {
		rewritten, ok := mapping[site.id]
		if !ok {
			rewritten = uniqueClaudeToolID(site.id, reserved)
			mapping[site.id] = rewritten
			reserved[rewritten] = struct{}{}
		}
		next, err := sjson.SetBytes(out, site.path, rewritten)
		if err != nil {
			return raw
		}
		out = next
	}
	return out
}

func uniqueClaudeToolID(id string, reserved map[string]struct{}) string {
	base := strings.TrimPrefix(id, "call_")
	var sanitized strings.Builder
	for _, char := range base {
		if (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') ||
			(char >= '0' && char <= '9') || char == '_' || char == '-' {
			sanitized.WriteRune(char)
		} else {
			sanitized.WriteByte('_')
		}
	}
	candidate := claudeToolIDPrefix + sanitized.String()
	if _, exists := reserved[candidate]; !exists {
		return candidate
	}
	for suffix := 2; ; suffix++ {
		candidateWithSuffix := candidate + "_" + strconv.Itoa(suffix)
		if _, exists := reserved[candidateWithSuffix]; !exists {
			return candidateWithSuffix
		}
	}
}
