package helper

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

// NormalizeChatCompletionID changes only the top-level ID of a chat completion.
// Splicing the string value preserves all other response bytes.
func NormalizeChatCompletionID(payload []byte) []byte {
	if !gjson.ValidBytes(payload) {
		return payload
	}
	root := gjson.ParseBytes(payload)
	if !root.IsObject() {
		return payload
	}
	object := root.Get("object").String()
	if object != "chat.completion" && object != "chat.completion.chunk" {
		return payload
	}
	var out []byte
	start := 0
	root.ForEach(func(key, id gjson.Result) bool {
		if key.String() != "id" || id.Type != gjson.String || strings.HasPrefix(id.String(), "chatcmpl-") {
			return true
		}
		suffix := id.String()
		for _, prefix := range []string{"chatcmpl-", "resp_", "msg_"} {
			if rest, ok := strings.CutPrefix(suffix, prefix); ok {
				suffix = rest
				break
			}
		}
		normalized, err := common.Marshal("chatcmpl-" + suffix)
		if err != nil {
			return true
		}
		out = append(out, payload[start:id.Index]...)
		out = append(out, normalized...)
		start = id.Index + len(id.Raw)
		return true
	})
	if out == nil {
		return payload
	}
	return append(out, payload[start:]...)
}
