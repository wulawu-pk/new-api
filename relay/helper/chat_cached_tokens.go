package helper

import (
	"strings"

	"github.com/tidwall/gjson"
)

func parseChatCompletion(payload []byte) gjson.Result {
	if gjson.ValidBytes(payload) {
		root := gjson.ParseBytes(payload)
		if root.IsObject() {
			switch root.Get("object").String() {
			case "chat.completion", "chat.completion.chunk":
				return root
			}
		}
	}
	return gjson.Result{}
}

// NormalizeChatCompletion applies client-visible defaults after channel-specific formatting.
func NormalizeChatCompletion(payload []byte) []byte {
	root := parseChatCompletion(payload)
	if !root.Exists() {
		return payload
	}
	out := ensureChatCachedTokens(payload, root)
	if len(out) != len(payload) {
		// Inserting a default can shift the byte offset of a subsequent ID.
		root = gjson.ParseBytes(out)
	}
	return normalizeChatCompletionID(out, root)
}

// EnsureChatCachedTokens fills a missing cache count without re-encoding usage.
func EnsureChatCachedTokens(payload []byte) []byte {
	return ensureChatCachedTokens(payload, parseChatCompletion(payload))
}

func ensureChatCachedTokens(payload []byte, root gjson.Result) []byte {
	const count = `"cached_tokens":0`
	const details = `{` + count + `}`
	var out []byte
	start := 0
	splice := func(from, to int, text string) {
		out = append(out, payload[start:from]...)
		out = append(out, text...)
		start = to
	}
	insert := func(obj gjson.Result, member string) {
		if strings.TrimSpace(obj.Raw[1:len(obj.Raw)-1]) != "" {
			member += ","
		}
		splice(obj.Index+1, obj.Index+1, member)
	}
	// Walk duplicate usage and detail objects too: last-key-wins clients must
	// see the default without discarding or reordering upstream members.
	root.ForEach(func(key, usage gjson.Result) bool {
		if key.String() != "usage" || !usage.IsObject() {
			return true
		}
		found := false
		usage.ForEach(func(key, value gjson.Result) bool {
			if key.String() == "prompt_tokens_details" {
				found = true
				switch {
				case value.Type == gjson.Null:
					splice(value.Index, value.Index+len(value.Raw), details)
				case value.IsObject() && !value.Get("cached_tokens").Exists():
					insert(value, count)
				}
			}
			return true
		})
		if !found {
			insert(usage, `"prompt_tokens_details":`+details)
		}
		return true
	})
	if out == nil {
		return payload
	}
	return append(out, payload[start:]...)
}
