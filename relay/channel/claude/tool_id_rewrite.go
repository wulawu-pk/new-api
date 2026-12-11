package claude

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// RewriteClaudeToolIDs rewrites tool IDs while preserving the original bytes
// when no eligible ID exists or the input is not valid JSON.
func RewriteClaudeToolIDs(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return raw
	}

	reserved := make(map[string]struct{})
	collectClaudeToolIDs(value, reserved)
	mapping := make(map[string]string)
	changed := rewriteClaudeToolIDsInValue(value, reserved, mapping)
	if !changed {
		return raw
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return encoded
}

func collectClaudeToolIDs(value any, reserved map[string]struct{}) {
	switch node := value.(type) {
	case map[string]any:
		for _, field := range []string{"id", "tool_use_id"} {
			if id, ok := node[field].(string); ok {
				reserved[id] = struct{}{}
			}
		}
		for _, child := range node {
			collectClaudeToolIDs(child, reserved)
		}
	case []any:
		for _, child := range node {
			collectClaudeToolIDs(child, reserved)
		}
	}
}

func rewriteClaudeToolIDsInValue(value any, reserved map[string]struct{}, mapping map[string]string) bool {
	changed := false
	switch node := value.(type) {
	case map[string]any:
		blockType, _ := node["type"].(string)
		field := ""
		switch blockType {
		case "tool_use":
			field = "id"
		case "tool_result":
			field = "tool_use_id"
		}
		if field != "" {
			if id, ok := node[field].(string); ok && !strings.HasPrefix(id, "toolu_") {
				rewritten, exists := mapping[id]
				if !exists {
					rewritten = uniqueClaudeToolID(id, reserved)
					mapping[id] = rewritten
					reserved[rewritten] = struct{}{}
				}
				node[field] = rewritten
				changed = true
			}
		}
		keys := make([]string, 0, len(node))
		for key := range node {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if rewriteClaudeToolIDsInValue(node[key], reserved, mapping) {
				changed = true
			}
		}
	case []any:
		for _, child := range node {
			if rewriteClaudeToolIDsInValue(child, reserved, mapping) {
				changed = true
			}
		}
	}
	return changed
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
	candidate := "toolu_" + sanitized.String()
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
