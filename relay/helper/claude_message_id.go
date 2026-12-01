package helper

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

// NormalizeClaudeMessageID rewrites only the ID string tokens of a Claude
// message or message_start, leaving the original payload untouched.
func NormalizeClaudeMessageID(payload []byte) []byte {
	root := gjson.ParseBytes(payload)
	kind := root.Get("type").String()
	if (kind != "message" && kind != "message_start") || !root.IsObject() || !gjson.ValidBytes(payload) {
		return payload
	}

	var out []byte
	start := 0
	rewriteIDs := func(obj gjson.Result) {
		obj.ForEach(func(k, id gjson.Result) bool {
			if k.Str != "id" || id.Type != gjson.String || id.Str == "" || strings.HasPrefix(id.Str, "msg_") {
				return true
			}
			suffix := id.Str
			for _, prefix := range []string{"resp_", "chatcmpl-", "chatcmpl_", "msg-"} {
				if rest, ok := strings.CutPrefix(suffix, prefix); ok {
					if rest != "" {
						suffix = rest
					}
					break
				}
			}
			normalized, err := common.Marshal("msg_" + suffix)
			if err == nil {
				out = append(out, payload[start:id.Index]...)
				out = append(out, normalized...)
				start = id.Index + len(id.Raw)
			}
			return true
		})
	}
	if kind == "message" {
		rewriteIDs(root)
	} else {
		root.ForEach(func(k, v gjson.Result) bool {
			if k.Str == "message" && v.IsObject() {
				rewriteIDs(v)
			}
			return true
		})
	}
	if out == nil {
		return payload
	}
	return append(out, payload[start:]...)
}
