package jsplugin

import (
	"fmt"
	"strings"

	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
)

func resolveAuth(meta pluginruntime.AuthMeta, apiKey, proxy string) (map[string]any, error) {
	typeName := strings.TrimSpace(meta.Type)
	if typeName == "" || typeName == "none" || typeName == "api_key" {
		return map[string]any{"authHeader": apiKey}, nil
	}
	return nil, fmt.Errorf("auth type %q is not supported", typeName)
}
