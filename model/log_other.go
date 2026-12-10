package model

import (
	"encoding/binary"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unsafe"

	"github.com/QuantumNous/new-api/common"
)

const (
	logOtherAdminInfoKey    = "admin_info"
	logOtherRootInfoKey     = "root_info"
	logOtherAuditInfoKey    = "audit_info"
	logOtherContentPartsKey = "content_parts"
)

// legacySensitiveLogOtherKeys are historical top-level fields that must never
// be written via SetPublic and must be stripped from user-visible projections.
var legacySensitiveLogOtherKeys = []string{
	"channel_id",
	"channel_name",
	"channel_type",
	"reject_reason",
	"violation_fee_marker",
	"upstream_error_type",
	"upstream_error_code",
	"upstream_model_name",
	"is_model_mapped",
}

// legacyPricingLogOtherKeys were written at the top level before they moved
// into admin_info. Customers no longer receive them; administrators still
// read old rows unchanged.
var legacyPricingLogOtherKeys = []string{
	"expr_b64",
	"request_rules",
	"response_model",
}

type logOtherVisibility int

const (
	logOtherVisibilityUser logOtherVisibility = iota
	logOtherVisibilityAdmin
	logOtherVisibilityRoot
)

// LogOther separates usage-log metadata by the audience allowed to see it.
// Its maps stay private so callers cannot accidentally place privileged fields
// in the user-visible top level.
type LogOther struct {
	public    map[string]any
	adminInfo map[string]any
	rootInfo  map[string]any
	auditInfo map[string]any
}

func NewLogOther() *LogOther {
	return &LogOther{}
}

func isReservedLogOtherKey(key string) bool {
	switch key {
	case logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey:
		return true
	default:
		return slices.Contains(legacySensitiveLogOtherKeys, key)
	}
}

// SetPublic records metadata that log owners may receive from self/token log APIs.
// It rejects role-scoped and legacy-sensitive keys so new writers cannot recreate
// the historical channel/reject-reason leak.
func (o *LogOther) SetPublic(key string, value any) bool {
	if o == nil || key == "" || isReservedLogOtherKey(key) {
		return false
	}
	if o.public == nil {
		o.public = make(map[string]any)
	}
	o.public[key] = value
	return true
}

func (o *LogOther) MergePublic(values map[string]any) {
	for key, value := range values {
		o.SetPublic(key, value)
	}
}

// setContent stores structured content under content_parts, which the web
// console renders in the viewer's language, and returns the English text kept
// in the content column for exports and API callers.
func (o *LogOther) setContent(parts []*common.Message) string {
	if len(parts) == 0 {
		return ""
	}
	o.SetPublic(logOtherContentPartsKey, parts)
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		texts = append(texts, part.Error())
	}
	return strings.Join(texts, ", ")
}

func (o *LogOther) SetAdmin(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.adminInfo == nil {
		o.adminInfo = make(map[string]any)
	}
	o.adminInfo[key] = value
	return true
}

func (o *LogOther) MergeAdmin(values map[string]any) {
	for key, value := range values {
		o.SetAdmin(key, value)
	}
}

func (o *LogOther) SetRoot(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.rootInfo == nil {
		o.rootInfo = make(map[string]any)
	}
	o.rootInfo[key] = value
	return true
}

func (o *LogOther) MergeRoot(values map[string]any) {
	for key, value := range values {
		o.SetRoot(key, value)
	}
}

func (o *LogOther) SetAudit(key string, value any) bool {
	if o == nil || key == "" {
		return false
	}
	if o.auditInfo == nil {
		o.auditInfo = make(map[string]any)
	}
	o.auditInfo[key] = value
	return true
}

func (o *LogOther) MergeAudit(values map[string]any) {
	for key, value := range values {
		o.SetAudit(key, value)
	}
}

func copyLogOtherMap(values map[string]any) map[string]any {
	if len(values) == 0 {
		return nil
	}
	copyValues := make(map[string]any, len(values))
	maps.Copy(copyValues, values)
	return copyValues
}

func (o *LogOther) toMap() map[string]any {
	result := make(map[string]any)
	if o == nil {
		return result
	}

	maps.Copy(result, o.public)
	if adminInfo := copyLogOtherMap(o.adminInfo); len(adminInfo) > 0 {
		result[logOtherAdminInfoKey] = adminInfo
	}
	if auditInfo := copyLogOtherMap(o.auditInfo); len(auditInfo) > 0 {
		result[logOtherAuditInfoKey] = auditInfo
	}
	if rootInfo := copyLogOtherMap(o.rootInfo); len(rootInfo) > 0 {
		result[logOtherRootInfoKey] = rootInfo
	}
	return result
}

func (o *LogOther) jsonString() string {
	if o == nil {
		return ""
	}
	data, err := common.Marshal(o.toMap())
	if err != nil {
		common.SysError(common.LogText("failed to marshal log other: %s", err.Error()))
		return ""
	}
	return string(data)
}

// JSONString returns the complete stored representation, including all
// privileged scopes. API projections must use the role-specific formatter.
func (o *LogOther) JSONString() string {
	return o.jsonString()
}

// CloneWithoutAdminKey returns a view with the listed admin-only keys removed. Routine
// backend log lines use it so privileged audit names stay in the stored record
// only. The original is unchanged.
func (o *LogOther) CloneWithoutAdminKey(keys ...string) *LogOther {
	if o == nil {
		return nil
	}
	clone := &LogOther{public: o.public, rootInfo: o.rootInfo, auditInfo: o.auditInfo}
	if o.adminInfo != nil {
		clone.adminInfo = make(map[string]any, len(o.adminInfo))
		for name, value := range o.adminInfo {
			if !slices.Contains(keys, name) {
				clone.adminInfo[name] = value
			}
		}
	}
	return clone
}

// Snapshot returns a detached top-level view for tests and read-only
// inspection. Mutating it cannot add or replace fields in LogOther.
func (o *LogOther) Snapshot() map[string]any {
	if o == nil {
		return nil
	}
	return o.toMap()
}

func (o *LogOther) MarshalJSON() ([]byte, error) {
	return common.Marshal(o.toMap())
}

func normalizeLegacyRejectReason(values map[string]json.RawMessage) bool {
	rejectReason, ok := values["reject_reason"]
	if !ok {
		return false
	}

	adminInfo := make(map[string]json.RawMessage)
	if rawAdminInfo, exists := values[logOtherAdminInfoKey]; exists {
		_ = common.Unmarshal(rawAdminInfo, &adminInfo)
	}
	if adminInfo == nil {
		adminInfo = make(map[string]json.RawMessage)
	}
	if _, exists := adminInfo["reject_reason"]; !exists {
		adminInfo["reject_reason"] = rejectReason
	}
	encodedAdminInfo, err := common.Marshal(adminInfo)
	if err != nil {
		return false
	}
	values[logOtherAdminInfoKey] = encodedAdminInfo
	delete(values, "reject_reason")
	return true
}

const (
	loSwarHigh = 0x8080808080808080
	loSwar01   = 0x0101010101010101
	loSwar20   = 0x2020202020202020
	loSwarQ    = 0x2222222222222222
	loSwarBS   = 0x5c5c5c5c5c5c5c5c
)

func loSkipWS(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '	' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

func loValidStringEsc(b []byte, i int) (int, bool) {
	if i >= len(b) || b[i] != '"' {
		return -1, false
	}
	p := i + 1
	n := len(b)
	hasEsc := false
	for p < n {
		for p+8 <= n {
			x := binary.LittleEndian.Uint64(b[p:])
			q := x ^ loSwarQ
			bs := x ^ loSwarBS
			if ((x | (x - loSwar20) | ((q - loSwar01) & ^q) | ((bs - loSwar01) & ^bs)) & loSwarHigh) != 0 {
				break
			}
			p += 8
		}
		if p >= n {
			return -1, hasEsc
		}
		c := b[p]
		if c == '"' {
			return p + 1, hasEsc
		}
		if c == '\\' {
			hasEsc = true
			p++
			if p >= n {
				return -1, true
			}
			switch b[p] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				p++
			case 'u':
				if p+5 > n {
					return -1, true
				}
				for k := 1; k <= 4; k++ {
					h := b[p+k]
					if !((h >= '0' && h <= '9') || (h >= 'a' && h <= 'f') || (h >= 'A' && h <= 'F')) {
						return -1, true
					}
				}
				p += 5
			default:
				return -1, true
			}
			continue
		}
		if c < 0x20 {
			return -1, hasEsc
		}
		p++
	}
	return -1, hasEsc
}

func loValidNumber(b []byte, p int) int {
	n := len(b)
	if p >= n {
		return -1
	}
	if b[p] == '-' {
		p++
		if p >= n {
			return -1
		}
	}
	if b[p] == '0' {
		p++
	} else if b[p] >= '1' && b[p] <= '9' {
		p++
		for p < n && b[p] >= '0' && b[p] <= '9' {
			p++
		}
	} else {
		return -1
	}
	if p < n && b[p] == '.' {
		p++
		if p >= n || b[p] < '0' || b[p] > '9' {
			return -1
		}
		p++
		for p < n && b[p] >= '0' && b[p] <= '9' {
			p++
		}
	}
	if p < n && (b[p] == 'e' || b[p] == 'E') {
		p++
		if p < n && (b[p] == '+' || b[p] == '-') {
			p++
		}
		if p >= n || b[p] < '0' || b[p] > '9' {
			return -1
		}
		p++
		for p < n && b[p] >= '0' && b[p] <= '9' {
			p++
		}
	}
	return p
}

func loValidValue(b []byte, p, depth int) int {
	if p >= len(b) || depth > 512 {
		return -1
	}
	switch b[p] {
	case '{':
		p = loSkipWS(b, p+1)
		if p >= len(b) {
			return -1
		}
		if b[p] == '}' {
			return p + 1
		}
		for {
			if b[p] != '"' {
				return -1
			}
			p, _ = loValidStringEsc(b, p)
			if p < 0 {
				return -1
			}
			p = loSkipWS(b, p)
			if p >= len(b) || b[p] != ':' {
				return -1
			}
			p = loSkipWS(b, p+1)
			p = loValidValue(b, p, depth+1)
			if p < 0 {
				return -1
			}
			p = loSkipWS(b, p)
			if p >= len(b) {
				return -1
			}
			if b[p] == ',' {
				p = loSkipWS(b, p+1)
				if p >= len(b) {
					return -1
				}
				continue
			}
			if b[p] == '}' {
				return p + 1
			}
			return -1
		}
	case '[':
		p = loSkipWS(b, p+1)
		if p >= len(b) {
			return -1
		}
		if b[p] == ']' {
			return p + 1
		}
		for {
			p = loValidValue(b, p, depth+1)
			if p < 0 {
				return -1
			}
			p = loSkipWS(b, p)
			if p >= len(b) {
				return -1
			}
			if b[p] == ',' {
				p = loSkipWS(b, p+1)
				if p >= len(b) {
					return -1
				}
				continue
			}
			if b[p] == ']' {
				return p + 1
			}
			return -1
		}
	case '"':
		end, _ := loValidStringEsc(b, p)
		return end
	case 't':
		if p+4 <= len(b) && b[p+1] == 'r' && b[p+2] == 'u' && b[p+3] == 'e' {
			return p + 4
		}
		return -1
	case 'f':
		if p+5 <= len(b) && b[p+1] == 'a' && b[p+2] == 'l' && b[p+3] == 's' && b[p+4] == 'e' {
			return p + 5
		}
		return -1
	case 'n':
		if p+4 <= len(b) && b[p+1] == 'u' && b[p+2] == 'l' && b[p+3] == 'l' {
			return p + 4
		}
		return -1
	default:
		return loValidNumber(b, p)
	}
}

func isUserDroppedLogOtherKey(key string) bool {
	switch key {
	case logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey,
		"channel_id", "channel_name", "channel_type", "reject_reason",
		"violation_fee_marker", "upstream_error_type", "upstream_error_code",
		"upstream_model_name", "is_model_mapped",
		"expr_b64", "request_rules", "response_model":
		return true
	default:
		return false
	}
}

func isPublicStreamStatusKey(key string) bool {
	switch key {
	case "status", "end_reason", "response_status", "error_count", "received_frames", "sent_frames":
		return true
	default:
		return false
	}
}

func loKeyBit(key string) uint64 {
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return 1 << (h & 63)
}

type loSpan struct {
	kStart, kEnd int
	vStart, vEnd int
	isStream     bool
}

// formatLogOtherJSON applies the role projection while keeping untouched JSON
// values as RawMessage. This preserves integers larger than JavaScript's safe
// range instead of round-tripping them through float64.
func formatLogOtherJSON(value string, visibility logOtherVisibility) string {
	if value == "" {
		return ""
	}
	if out, ok := formatLogOtherJSONFast(value, visibility); ok {
		return out
	}
	return formatLogOtherJSONSlow(value, visibility)
}

func formatLogOtherJSONFast(value string, visibility logOtherVisibility) (string, bool) {
	b := unsafe.Slice(unsafe.StringData(value), len(value))
	p := loSkipWS(b, 0)
	if p >= len(b) {
		return "", false
	}
	if b[p] == 'n' {
		if p+4 <= len(b) && b[p+1] == 'u' && b[p+2] == 'l' && b[p+3] == 'l' && loSkipWS(b, p+4) == len(b) {
			return value, true
		}
		return "", false
	}
	if b[p] != '{' {
		return "", false
	}
	if visibility != logOtherVisibilityUser {
		if !strings.Contains(value, "reject_reason") && !strings.Contains(value, `\u`) &&
			(visibility == logOtherVisibilityRoot || !strings.Contains(value, logOtherRootInfoKey)) {
			end := loValidValue(b, p, 0)
			if end >= 0 && loSkipWS(b, end) == len(b) {
				return value, true
			}
			return "", false
		}
	}
	p = loSkipWS(b, p+1)
	if p >= len(b) {
		return "", false
	}
	if b[p] == '}' {
		if loSkipWS(b, p+1) == len(b) {
			return value, true
		}
		return "", false
	}

	var spanBuf [32]loSpan
	spans := spanBuf[:0]
	var bloom uint64
	changed := false
	streamFiltered := false
	var streamSpansBuf [8]loSpan
	streamSpans := streamSpansBuf[:0]

	for {
		if b[p] != '"' {
			return "", false
		}
		kStart := p
		kEnd, kEsc := loValidStringEsc(b, p)
		if kEnd < 0 || kEsc {
			return "", false
		}
		p = loSkipWS(b, kEnd)
		if p >= len(b) || b[p] != ':' {
			return "", false
		}
		vStart := loSkipWS(b, p+1)
		if vStart >= len(b) {
			return "", false
		}

		key := value[kStart+1 : kEnd-1]
		bit := loKeyBit(key)
		if bloom&bit != 0 {
			for _, s := range spans {
				if value[s.kStart+1:s.kEnd-1] == key {
					return "", false
				}
			}
		}
		bloom |= bit

		var vEnd int
		keep := true
		isStream := false

		if visibility == logOtherVisibilityUser {
			switch key {
			case "violation_fee":
				return "", false
			case "stream_status":
				changed = true
				if b[vStart] == '{' {
					sp := loSkipWS(b, vStart+1)
					if sp >= len(b) {
						return "", false
					}
					if b[sp] == '}' {
						vEnd = sp + 1
						isStream = true
					} else {
						var sBloom uint64
						sClean := true
						for {
							if b[sp] != '"' {
								return "", false
							}
							skStart := sp
							skEnd, skEsc := loValidStringEsc(b, sp)
							if skEnd < 0 || skEsc {
								return "", false
							}
							sp = loSkipWS(b, skEnd)
							if sp >= len(b) || b[sp] != ':' {
								return "", false
							}
							svStart := loSkipWS(b, sp+1)
							svEnd := loValidValue(b, svStart, 1)
							if svEnd < 0 {
								return "", false
							}
							sKey := value[skStart+1 : skEnd-1]
							sBit := loKeyBit(sKey)
							if sBloom&sBit != 0 {
								return "", false
							}
							sBloom |= sBit
							if isPublicStreamStatusKey(sKey) {
								streamSpans = append(streamSpans, loSpan{kStart: skStart, kEnd: skEnd, vStart: svStart, vEnd: svEnd})
							} else {
								sClean = false
							}
							sp = loSkipWS(b, svEnd)
							if sp >= len(b) {
								return "", false
							}
							if b[sp] == ',' {
								sp = loSkipWS(b, sp+1)
								if sp >= len(b) {
									return "", false
								}
								continue
							}
							if b[sp] == '}' {
								vEnd = sp + 1
								break
							}
							return "", false
						}
						isStream = !sClean
						streamFiltered = !sClean
					}
				} else {
					vEnd = loValidValue(b, vStart, 1)
					if vEnd < 0 {
						return "", false
					}
					keep = false
				}
			default:
				vEnd = loValidValue(b, vStart, 1)
				if vEnd < 0 {
					return "", false
				}
				if isUserDroppedLogOtherKey(key) {
					keep = false
					changed = true
				}
			}
		} else {
			if key == "reject_reason" {
				return "", false
			}
			vEnd = loValidValue(b, vStart, 1)
			if vEnd < 0 {
				return "", false
			}
			if visibility == logOtherVisibilityAdmin && key == logOtherRootInfoKey {
				keep = false
				changed = true
			}
		}

		if keep {
			spans = append(spans, loSpan{kStart: kStart, kEnd: kEnd, vStart: vStart, vEnd: vEnd, isStream: isStream})
		}

		p = loSkipWS(b, vEnd)
		if p >= len(b) {
			return "", false
		}
		if b[p] == ',' {
			p = loSkipWS(b, p+1)
			if p >= len(b) {
				return "", false
			}
			continue
		}
		if b[p] == '}' {
			if loSkipWS(b, p+1) != len(b) {
				return "", false
			}
			break
		}
		return "", false
	}

	if !changed {
		return value, true
	}
	out := make([]byte, 0, len(value))
	out = append(out, '{')
	for i, s := range spans {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, value[s.kStart:s.kEnd]...)
		out = append(out, ':')
		if s.isStream && streamFiltered {
			out = append(out, '{')
			for j, ss := range streamSpans {
				if j > 0 {
					out = append(out, ',')
				}
				out = append(out, value[ss.kStart:ss.kEnd]...)
				out = append(out, ':')
				out = append(out, value[ss.vStart:ss.vEnd]...)
			}
			out = append(out, '}')
		} else {
			out = append(out, value[s.vStart:s.vEnd]...)
		}
	}
	out = append(out, '}')
	return unsafe.String(unsafe.SliceData(out), len(out)), true
}

func formatLogOtherJSONSlow(value string, visibility logOtherVisibility) string {
	if value == "" {
		return ""
	}
	var values map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(value, &values); err != nil {
		if visibility == logOtherVisibilityRoot {
			return value
		}
		return "{}"
	}

	changed := false
	if visibility == logOtherVisibilityUser {
		if _, fee := values["violation_fee"]; fee {
			for _, key := range []string{"base_amount", "group_ratio", "violation_fee_code"} {
				if _, ok := values[key]; ok {
					delete(values, key)
					changed = true
				}
			}
		}
		if raw, ok := values["stream_status"]; ok {
			var status map[string]json.RawMessage
			delete(values, "stream_status")
			if common.Unmarshal(raw, &status) == nil && status != nil {
				for key := range status {
					switch key {
					case "status", "end_reason", "response_status", "error_count", "received_frames", "sent_frames":
					default:
						delete(status, key)
					}
				}
				if public, err := common.Marshal(status); err == nil {
					values["stream_status"] = public
				}
			}
			changed = true
		}
		for _, key := range []string{logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey} {
			if _, exists := values[key]; exists {
				delete(values, key)
				changed = true
			}
		}
		for _, key := range legacySensitiveLogOtherKeys {
			if _, exists := values[key]; exists {
				delete(values, key)
				changed = true
			}
		}
		for _, key := range legacyPricingLogOtherKeys {
			if _, exists := values[key]; exists {
				delete(values, key)
				changed = true
			}
		}
	} else {
		changed = normalizeLegacyRejectReason(values)
		if visibility == logOtherVisibilityAdmin {
			if _, exists := values[logOtherRootInfoKey]; exists {
				delete(values, logOtherRootInfoKey)
				changed = true
			}
		}
	}

	if !changed {
		return value
	}
	formatted, err := common.Marshal(values)
	if err != nil {
		if visibility == logOtherVisibilityRoot {
			return value
		}
		return "{}"
	}
	return string(formatted)
}
