package helper

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"unsafe"

	"github.com/tidwall/gjson"
)

var (
	kwUsage   = []byte("usage")
	kwMessage = []byte("message")
	kwEscU    = []byte(`\u`)
)

func bytesToStringRO(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func skipJSONWS(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONStringEnd scans a JSON string starting at b[i] == '"' and returns
// the index immediately past the closing '"' along with whether any backslash
// escape appeared inside the string. Returns -1 on unterminated strings.
func scanJSONStringEnd(b []byte, i int) (int, bool) {
	p := i + 1
	hasEsc := false
	for p < len(b) {
		q := bytes.IndexByte(b[p:], '"')
		if q < 0 {
			return -1, hasEsc
		}
		bs := bytes.IndexByte(b[p:p+q], '\\')
		if bs < 0 {
			return p + q + 1, hasEsc
		}
		hasEsc = true
		p += bs + 2
		if p > len(b) {
			return -1, true
		}
	}
	return -1, hasEsc
}

// skipJSONValue skips one JSON value starting at b[i] (assumed non-whitespace)
// and returns the index immediately past its end, or -1 on structural error.
func skipJSONValue(b []byte, i int) int {
	if i >= len(b) {
		return -1
	}
	switch b[i] {
	case '"':
		end, _ := scanJSONStringEnd(b, i)
		return end
	case '{', '[':
		depth := 1
		p := i + 1
		for p < len(b) && depth > 0 {
			switch b[p] {
			case '"':
				end, _ := scanJSONStringEnd(b, p)
				if end < 0 {
					return -1
				}
				p = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
			p++
		}
		if depth != 0 {
			return -1
		}
		return p
	default:
		p := i
		for p < len(b) {
			switch b[p] {
			case ' ', '\t', '\n', '\r', ',', '}', ']':
				if p == i {
					return -1
				}
				return p
			}
			p++
		}
		if p == i {
			return -1
		}
		return p
	}
}

// jsonObjectEach walks the direct members of the JSON object starting at
// objStart (where b[objStart] == '{'). It returns (objEnd, true) on complete
// walk, (-1, true) if fn stopped early, or (-1, false) on structural error.
func jsonObjectEach(b []byte, objStart int, fn func(keyStart, keyEnd int, keyEsc bool, valStart, valEnd int) bool) (int, bool) {
	if objStart >= len(b) || b[objStart] != '{' {
		return -1, false
	}
	p := skipJSONWS(b, objStart+1)
	if p >= len(b) {
		return -1, false
	}
	if b[p] == '}' {
		return p + 1, true
	}
	for {
		if b[p] != '"' {
			return -1, false
		}
		keyStart := p
		keyEnd, keyEsc := scanJSONStringEnd(b, p)
		if keyEnd < 0 {
			return -1, false
		}
		p = skipJSONWS(b, keyEnd)
		if p >= len(b) || b[p] != ':' {
			return -1, false
		}
		valStart := skipJSONWS(b, p+1)
		if valStart >= len(b) {
			return -1, false
		}
		valEnd := skipJSONValue(b, valStart)
		if valEnd < 0 {
			return -1, false
		}
		if !fn(keyStart, keyEnd, keyEsc, valStart, valEnd) {
			return -1, true
		}
		p = skipJSONWS(b, valEnd)
		if p >= len(b) {
			return -1, false
		}
		if b[p] == ',' {
			p = skipJSONWS(b, p+1)
			if p >= len(b) {
				return -1, false
			}
			continue
		}
		if b[p] == '}' {
			return p + 1, true
		}
		return -1, false
	}
}

func jsonStringValue(b []byte, start, end int, hasEsc bool) string {
	if !hasEsc {
		if end-start <= 2 {
			return ""
		}
		return bytesToStringRO(b[start+1 : end-1])
	}
	return gjson.Parse(bytesToStringRO(b[start:end])).Str
}

func jsonKeyEquals(b []byte, keyStart, keyEnd int, keyEsc bool, target string) bool {
	if !keyEsc {
		return endMinusStart(keyStart, keyEnd) == len(target) && string(b[keyStart+1:keyEnd-1]) == target
	}
	return gjson.Parse(bytesToStringRO(b[keyStart:keyEnd])).Str == target
}

func endMinusStart(keyStart, keyEnd int) int {
	return keyEnd - keyStart - 2
}

type byteSplice struct {
	from int
	to   int
	text string
}

func applySplices(payload []byte, splices []byteSplice) []byte {
	delta := 0
	for _, s := range splices {
		delta += len(s.text) - (s.to - s.from)
	}
	out := make([]byte, 0, len(payload)+delta)
	pos := 0
	for _, s := range splices {
		out = append(out, payload[pos:s.from]...)
		out = append(out, s.text...)
		pos = s.to
	}
	out = append(out, payload[pos:]...)
	return out
}

// isJSONNumberStart reports whether c can begin a JSON number (in valid JSON).
func isJSONNumberStart(c byte) bool {
	return (c >= '0' && c <= '9') || c == '-'
}

// isJSONNull checks whether b[start:end] is the literal null.
func isJSONNull(b []byte, start, end int) bool {
	return end-start == 4 && b[start] == 'n' && b[start+1] == 'u' && b[start+2] == 'l' && b[start+3] == 'l'
}

// Exported fast-JSON scanning and validation primitives shared across relay channels.

func BytesToStringRO(b []byte) string       { return bytesToStringRO(b) }
func StringToBytesRO(s string) []byte       { return stringToBytesRO(s) }
func SkipJSONWS(b []byte, i int) int        { return skipJSONWS(b, i) }
func ScanJSONStringEnd(b []byte, i int) (int, bool) { return scanJSONStringEnd(b, i) }
func SkipJSONValue(b []byte, i int) int     { return skipJSONValue(b, i) }
func IsJSONNumberStart(c byte) bool         { return isJSONNumberStart(c) }
func IsJSONNull(b []byte, start, end int) bool { return isJSONNull(b, start, end) }

func JSONObjectEach(b []byte, objStart int, fn func(keyStart, keyEnd int, keyEsc bool, valStart, valEnd int) bool) (int, bool) {
	return jsonObjectEach(b, objStart, fn)
}

func JSONArrayEach(b []byte, arrStart int, fn func(idx int, valStart, valEnd int) bool) (int, bool) {
	if arrStart >= len(b) || b[arrStart] != '[' {
		return -1, false
	}
	p := skipJSONWS(b, arrStart+1)
	if p >= len(b) {
		return -1, false
	}
	if b[p] == ']' {
		return p + 1, true
	}
	idx := 0
	for {
		valStart := p
		valEnd := skipJSONValue(b, valStart)
		if valEnd < 0 {
			return -1, false
		}
		if !fn(idx, valStart, valEnd) {
			return -1, true
		}
		idx++
		p = skipJSONWS(b, valEnd)
		if p >= len(b) {
			return -1, false
		}
		if b[p] == ',' {
			p = skipJSONWS(b, p+1)
			if p >= len(b) {
				return -1, false
			}
			continue
		}
		if b[p] == ']' {
			return p + 1, true
		}
		return -1, false
	}
}

func JSONStringValue(b []byte, start, end int, hasEsc bool) string {
	return jsonStringValue(b, start, end, hasEsc)
}

func JSONKeyEquals(b []byte, keyStart, keyEnd int, keyEsc bool, target string) bool {
	return jsonKeyEquals(b, keyStart, keyEnd, keyEsc, target)
}

func AppendJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x20 && c != '"' && c != '\\' {
			continue
		}
		dst = append(dst, s[start:i]...)
		switch c {
		case '"':
			dst = append(dst, '\\', '"')
		case '\\':
			dst = append(dst, '\\', '\\')
		case '\b':
			dst = append(dst, '\\', 'b')
		case '\f':
			dst = append(dst, '\\', 'f')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		case '	':
			dst = append(dst, '\\', 't')
		default:
			const hex = "0123456789abcdef"
			dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xf])
		}
		start = i + 1
	}
	dst = append(dst, s[start:]...)
	dst = append(dst, '"')
	return dst
}

func AppendJSONStringBytes(dst, s []byte) []byte {
	return AppendJSONString(dst, bytesToStringRO(s))
}

const (
	swarHigh = 0x8080808080808080
	swar01   = 0x0101010101010101
	swar20   = 0x2020202020202020
	swarQ    = 0x2222222222222222
	swarBS   = 0x5c5c5c5c5c5c5c5c
)

// ValidJSONBytes validates b strictly according to RFC 8259 / gjson.ValidBytes
// with a SWAR fast path for printable ASCII runs inside strings.
func ValidJSONBytes(b []byte) bool {
	p := skipJSONWS(b, 0)
	if p >= len(b) {
		return false
	}
	end := validJSONValue(b, p, 0)
	if end < 0 {
		return false
	}
	return skipJSONWS(b, end) == len(b)
}

func validJSONValue(b []byte, p, depth int) int {
	if p >= len(b) {
		return -1
	}
	if depth > 4096 {
		if gjson.ValidBytes(b) {
			return len(b)
		}
		return -1
	}
	switch b[p] {
	case '{':
		p = skipJSONWS(b, p+1)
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
			p = validJSONString(b, p)
			if p < 0 {
				return -1
			}
			p = skipJSONWS(b, p)
			if p >= len(b) || b[p] != ':' {
				return -1
			}
			p = skipJSONWS(b, p+1)
			p = validJSONValue(b, p, depth+1)
			if p < 0 {
				return -1
			}
			p = skipJSONWS(b, p)
			if p >= len(b) {
				return -1
			}
			if b[p] == ',' {
				p = skipJSONWS(b, p+1)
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
		p = skipJSONWS(b, p+1)
		if p >= len(b) {
			return -1
		}
		if b[p] == ']' {
			return p + 1
		}
		for {
			p = validJSONValue(b, p, depth+1)
			if p < 0 {
				return -1
			}
			p = skipJSONWS(b, p)
			if p >= len(b) {
				return -1
			}
			if b[p] == ',' {
				p = skipJSONWS(b, p+1)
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
		return validJSONString(b, p)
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
		return validJSONNumber(b, p)
	}
}

func validJSONString(b []byte, i int) int {
	end, _ := validJSONStringEsc(b, i)
	return end
}

// ValidJSONStringEnd validates a JSON string starting at b[i] == '"' and
// returns the index immediately past the closing '"' and whether any backslash
// escape occurred. Returns (-1, false) if invalid.
func ValidJSONStringEnd(b []byte, i int) (int, bool) {
	return validJSONStringEsc(b, i)
}

// ValidJSONValueEnd validates one JSON value starting at b[p] and returns the
// index immediately past it, or -1 if invalid.
func ValidJSONValueEnd(b []byte, p int) int {
	return validJSONValue(b, p, 0)
}

// ValidJSONNumberEnd validates a JSON number starting at b[p] and returns the
// index immediately past it, or -1 if invalid.
func ValidJSONNumberEnd(b []byte, p int) int {
	return validJSONNumber(b, p)
}

func validJSONStringEsc(b []byte, i int) (int, bool) {
	if i >= len(b) || b[i] != '"' {
		return -1, false
	}
	p := i + 1
	n := len(b)
	hasEsc := false
	for p < n {
		for p+8 <= n {
			x := binary.LittleEndian.Uint64(b[p:])
			q := x ^ swarQ
			bs := x ^ swarBS
			if ((x | (x - swar20) | ((q - swar01) & ^q) | ((bs - swar01) & ^bs)) & swarHigh) != 0 {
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

func validJSONNumber(b []byte, p int) int {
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

func ParseJSONInt(b []byte) (int, bool) {
	v, err := strconv.Atoi(bytesToStringRO(b))
	return v, err == nil
}
