package helper

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

func TestValidJSONBytesMatchesGjson(t *testing.T) {
	cases := []string{
		``, ` `, `null`, `true`, `false`, `tru`, `fals`, `nul`,
		`0`, `-0`, `01`, `-01`, `123`, `-123.45e+6`, `1e`, `1.`, `.1`, `-`, `1.2.3`,
		`""`, `"abc"`, `"hello world 1234567890 abcdefghijklmnop"`,
		`"\n\t\r\b\f\/\\\"\\u0041"`, `"\u0041"`, `"\u004g"`, `"\u123"`, `"\x"`,
		"\"raw\nnewline\"", "\"raw\x00null\"", "\"raw\x1fctrl\"",
		"\"你好世界🌍\"", "\"\xff\"", "\"\xc3\x28\"",
		`{}`, `[]`, `{"a":1}`, `{"a":1,}`, `[1,2,]`, `{"a":1} trailing`,
		`{"a":[true,false,null,{"b":"` + strings.Repeat("x", 100) + `"}]}`,
		`{1:2}`, `{"a" 1}`, `{"a":}`, `[`, `{`, `}`, `]`,
	}
	for _, tc := range cases {
		b := []byte(tc)
		got := ValidJSONBytes(b)
		want := gjson.ValidBytes(b)
		if got != want {
			t.Errorf("ValidJSONBytes(%q) = %v, gjson.ValidBytes = %v", tc, got, want)
		}
	}
}
