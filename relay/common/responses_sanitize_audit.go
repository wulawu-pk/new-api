package common

import (
	"slices"
	"strings"
	"sync"

	appcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

type ResponsesSanitizeAudit struct {
	mu                    sync.Mutex
	frames, items, fields []string
	truncated             bool
}

func NewResponsesSanitizeAudit() *ResponsesSanitizeAudit { return &ResponsesSanitizeAudit{} }
func auditName(name string) string {
	if len(name) == 0 || len(name) > 64 {
		return "?"
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return "?"
		}
	}
	return name
}
func (a *ResponsesSanitizeAudit) add(list *[]string, limit int, name string) {
	name = auditName(name)
	a.mu.Lock()
	defer a.mu.Unlock()
	if slices.Contains(*list, name) {
		return
	}
	if len(*list) >= limit {
		a.truncated = true
		return
	}
	*list = append(*list, strings.Clone(name))
}
func (a *ResponsesSanitizeAudit) AddDroppedFrame(name string) {
	if a != nil {
		a.add(&a.frames, 32, name)
	}
}
func (a *ResponsesSanitizeAudit) AddDroppedItemType(name string) {
	if a != nil {
		a.add(&a.items, 32, name)
	}
}
func (a *ResponsesSanitizeAudit) AddDroppedField(name string) {
	if a != nil {
		a.add(&a.fields, 64, name)
	}
}
func (a *ResponsesSanitizeAudit) Map() map[string]any {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.frames)+len(a.items)+len(a.fields) == 0 {
		return nil
	}
	m := map[string]any{}
	for key, list := range map[string][]string{"dropped_frames": a.frames, "dropped_item_types": a.items, "dropped_fields": a.fields} {
		if len(list) > 0 {
			m[key] = slices.Clone(list)
		}
	}
	if a.truncated {
		m["truncated"] = true
	}
	return m
}

var auditInitMu sync.Mutex

func GetResponsesSanitizeAudit(c *gin.Context) *ResponsesSanitizeAudit {
	return getSanitizeAudit(c, constant.ContextKeyResponsesSanitizeAudit)
}

func GetChatSanitizeAudit(c *gin.Context) *ResponsesSanitizeAudit {
	return getSanitizeAudit(c, constant.ContextKeyChatSanitizeAudit)
}

// GetClaudeSanitizeAudit returns the accumulator that records the fields and
// frames dropped from a native Anthropic Messages response.
func GetClaudeSanitizeAudit(c *gin.Context) *ResponsesSanitizeAudit {
	return getSanitizeAudit(c, constant.ContextKeyClaudeSanitizeAudit)
}

func getSanitizeAudit(c *gin.Context, key constant.ContextKey) *ResponsesSanitizeAudit {
	if c == nil {
		return nil
	}
	if a := peekSanitizeAudit(c, key); a != nil {
		return a
	}
	auditInitMu.Lock()
	defer auditInitMu.Unlock()
	if a := peekSanitizeAudit(c, key); a != nil {
		return a
	}
	a := NewResponsesSanitizeAudit()
	appcommon.SetContextKey(c, key, a)
	return a
}
func PeekResponsesSanitizeAudit(c *gin.Context) *ResponsesSanitizeAudit {
	return peekSanitizeAudit(c, constant.ContextKeyResponsesSanitizeAudit)
}
func PeekChatSanitizeAudit(c *gin.Context) *ResponsesSanitizeAudit {
	return peekSanitizeAudit(c, constant.ContextKeyChatSanitizeAudit)
}

// PeekClaudeSanitizeAudit reports the native-Messages drops without creating an
// accumulator, so a clean request leaves no admin_info entry behind.
func PeekClaudeSanitizeAudit(c *gin.Context) *ResponsesSanitizeAudit {
	return peekSanitizeAudit(c, constant.ContextKeyClaudeSanitizeAudit)
}
func peekSanitizeAudit(c *gin.Context, key constant.ContextKey) *ResponsesSanitizeAudit {
	if c == nil {
		return nil
	}
	a, _ := appcommon.GetContextKeyType[*ResponsesSanitizeAudit](c, key)
	return a
}
