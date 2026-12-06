package pbt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	// DefaultSeed is a fixed deterministic seed so every CI / local run is
	// reproducible. Override with PBT_SEED=<uint64> to explore new seeds.
	DefaultSeed uint64 = 0x5045524F41495042 // "PEROAIPB"
	// DefaultTrials is the baseline sample count per property. Override with
	// PBT_TRIALS=<int> when hunting deeper edge cases.
	DefaultTrials = 250
)

// Seed returns the active deterministic PRNG seed, honoring PBT_SEED if set.
func Seed(salt uint64) uint64 {
	base := DefaultSeed
	if raw := strings.TrimSpace(os.Getenv("PBT_SEED")); raw != "" {
		if parsed, err := strconv.ParseUint(raw, 0, 64); err == nil {
			base = parsed
		}
	}
	return base ^ (salt * 0x9E3779B97F4A7C15)
}

// Trials returns the trial count for a property, honoring PBT_TRIALS if set.
func Trials(defaultN int) int {
	if defaultN <= 0 {
		defaultN = DefaultTrials
	}
	if raw := strings.TrimSpace(os.Getenv("PBT_TRIALS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			return parsed
		}
	}
	return defaultN
}

// NewRNG builds a deterministic PCG generator keyed by property name.
func NewRNG(name string) *rand.Rand {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(name); i++ {
		h ^= uint64(name[i])
		h *= 1099511628211
	}
	s1 := Seed(h)
	s2 := Seed(h ^ 0xA0761D6478BD642F)
	return rand.New(rand.NewPCG(s1, s2))
}

// ForAll runs `trials` generated samples against `prop`. On the first failure,
// if `shrink` is non-nil, it greedily shrinks the counterexample to a minimal
// failing input and reports both the original and shrunk cases along with the
// seed.
func ForAll[T any](
	t *testing.T,
	name string,
	trials int,
	gen func(r *rand.Rand) T,
	shrink func(v T) []T,
	prop func(v T) error,
) {
	t.Helper()
	n := Trials(trials)
	rng := NewRNG(name)
	for i := 0; i < n; i++ {
		sample := gen(rng)
		if err := prop(sample); err != nil {
			minimal := sample
			minimalErr := err
			shrinkSteps := 0
			if shrink != nil {
				for step := 0; step < 200; step++ {
					improved := false
					for _, cand := range shrink(minimal) {
						if candErr := prop(cand); candErr != nil {
							minimal = cand
							minimalErr = candErr
							shrinkSteps++
							improved = true
							break
						}
					}
					if !improved {
						break
					}
				}
			}
			t.Fatalf("PBT[%s] failed at trial %d/%d (seed=0x%x, shrink_steps=%d)\nminimal counterexample: %#v\nerror: %v\noriginal counterexample: %#v",
				name, i+1, n, Seed(0), shrinkSteps, minimal, minimalErr, sample)
		}
	}
}

// Check runs a counterexample search without failing t immediately; useful for
// documenting known defects with explicit assertions on the shrunk failure.
func Check[T any](
	name string,
	trials int,
	gen func(r *rand.Rand) T,
	shrink func(v T) []T,
	prop func(v T) error,
) (failed bool, minimal T, err error) {
	n := Trials(trials)
	rng := NewRNG(name)
	for i := 0; i < n; i++ {
		sample := gen(rng)
		if e := prop(sample); e != nil {
			minVal := sample
			minErr := e
			if shrink != nil {
				for step := 0; step < 200; step++ {
					improved := false
					for _, cand := range shrink(minVal) {
						if ce := prop(cand); ce != nil {
							minVal = cand
							minErr = ce
							improved = true
							break
						}
					}
					if !improved {
						break
					}
				}
			}
			return true, minVal, minErr
		}
	}
	var zero T
	return false, zero, nil
}

// --- Primitive Generators ---

func Pick[T any](r *rand.Rand, items ...T) T {
	return items[r.IntN(len(items))]
}

func IntRange(r *rand.Rand, lo, hi int) int {
	if hi <= lo {
		return lo
	}
	return lo + r.IntN(hi-lo+1)
}

func Int64Range(r *rand.Rand, lo, hi int64) int64 {
	if hi <= lo {
		return lo
	}
	return lo + r.Int64N(hi-lo+1)
}

func Bool(r *rand.Rand) bool {
	return r.IntN(2) == 1
}

const (
	alphaNum = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	identSet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"
	hexLower = "0123456789abcdef"
)

func AlphaNum(r *rand.Rand, minLen, maxLen int) string {
	n := IntRange(r, minLen, maxLen)
	b := make([]byte, n)
	for i := range b {
		b[i] = alphaNum[r.IntN(len(alphaNum))]
	}
	return string(b)
}

func Ident(r *rand.Rand, minLen, maxLen int) string {
	n := IntRange(r, minLen, maxLen)
	b := make([]byte, n)
	for i := range b {
		b[i] = identSet[r.IntN(len(identSet))]
	}
	return string(b)
}

func Hex(r *rand.Rand, length int) string {
	b := make([]byte, length)
	for i := range b {
		b[i] = hexLower[r.IntN(len(hexLower))]
	}
	return string(b)
}

var utf8Alphabet = []rune{
	'a', 'b', 'c', 'E', 'N', 'D', 'S', 'T', 'O', 'P', '0', '1', ' ', '\n', '\t', '"', '\\', '/', '.', '-', '_', ':',
	'中', '文', '停', '止', '词', '测', '试', '，', '。',
	'é', 'ñ', 'ü', 'λ', 'Ω',
	'🚀', '🎯', '🔥', '✅', '🧪',
}

// UTF8String generates valid UTF-8 strings containing ASCII, CJK, accented
// Latin/Greek, JSON punctuation, and 4-byte emoji runes.
func UTF8String(r *rand.Rand, minRunes, maxRunes int) string {
	n := IntRange(r, minRunes, maxRunes)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteRune(utf8Alphabet[r.IntN(len(utf8Alphabet))])
	}
	return b.String()
}

// SplitUTF8 partitions a valid UTF-8 string into 1..maxChunks non-empty valid
// UTF-8 chunks whose concatenation equals s.
func SplitUTF8(r *rand.Rand, s string, maxChunks int) []string {
	runes := []rune(s)
	if len(runes) == 0 {
		return []string{""}
	}
	if maxChunks <= 1 || len(runes) == 1 {
		return []string{s}
	}
	numChunks := IntRange(r, 1, min(maxChunks, len(runes)))
	if numChunks == 1 {
		return []string{s}
	}
	// Choose numChunks-1 sorted cut indices in [1, len(runes)-1].
	cuts := make([]int, 0, numChunks-1)
	used := make(map[int]bool, numChunks-1)
	for len(cuts) < numChunks-1 {
		c := IntRange(r, 1, len(runes)-1)
		if !used[c] {
			used[c] = true
			cuts = append(cuts, c)
		}
	}
	// insertion sort cuts
	for i := 1; i < len(cuts); i++ {
		for j := i; j > 0 && cuts[j-1] > cuts[j]; j-- {
			cuts[j-1], cuts[j] = cuts[j], cuts[j-1]
		}
	}
	out := make([]string, 0, numChunks)
	prev := 0
	for _, c := range cuts {
		out = append(out, string(runes[prev:c]))
		prev = c
	}
	out = append(out, string(runes[prev:]))
	return out
}

// --- JSON Generators ---

// RandomJSONValue generates arbitrary valid JSON bytes up to depth.
func RandomJSONValue(r *rand.Rand, depth int) []byte {
	if depth <= 0 {
		switch r.IntN(5) {
		case 0:
			return []byte("null")
		case 1:
			if Bool(r) {
				return []byte("true")
			}
			return []byte("false")
		case 2:
			return []byte(strconv.FormatInt(Int64Range(r, -100000, 100000), 10))
		case 3:
			return []byte(fmt.Sprintf("%.4f", r.Float64()*1000-500))
		default:
			b, _ := json.Marshal(UTF8String(r, 0, 12))
			return b
		}
	}
	switch r.IntN(7) {
	case 0, 1, 2, 3:
		return RandomJSONValue(r, 0)
	case 4:
		n := IntRange(r, 0, 4)
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i := 0; i < n; i++ {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.Write(RandomJSONValue(r, depth-1))
		}
		buf.WriteByte(']')
		return buf.Bytes()
	default:
		return RandomJSONObject(r, depth-1, 0, 4)
	}
}

// RandomJSONObject generates a valid JSON object with random keys and values.
func RandomJSONObject(r *rand.Rand, depth, minFields, maxFields int) []byte {
	n := IntRange(r, minFields, maxFields)
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i := 0; i < n; i++ {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, _ := json.Marshal("k_" + Ident(r, 1, 8))
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(RandomJSONValue(r, depth))
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

// RawObjectEntry is a single key/raw-value pair for constructing JSON objects
// (including objects with intentionally duplicated keys).
type RawObjectEntry struct {
	Key string
	Raw []byte
}

// BuildRawJSONObject joins entries into a valid JSON object preserving order
// and duplicate keys.
func BuildRawJSONObject(entries []RawObjectEntry) []byte {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, e := range entries {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, _ := json.Marshal(e.Key)
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(e.Raw)
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

// --- Shrinkers ---

func ShrinkString(s string) []string {
	runes := []rune(s)
	if len(runes) == 0 {
		return nil
	}
	var out []string
	out = append(out, "")
	if len(runes) > 1 {
		mid := len(runes) / 2
		out = append(out, string(runes[:mid]), string(runes[mid:]))
		for i := range runes {
			cand := make([]rune, 0, len(runes)-1)
			cand = append(cand, runes[:i]...)
			cand = append(cand, runes[i+1:]...)
			out = append(out, string(cand))
		}
	}
	return out
}

func ShrinkStrings(xs []string) [][]string {
	var out [][]string
	if len(xs) > 1 {
		for i := range xs {
			cand := make([]string, 0, len(xs)-1)
			cand = append(cand, xs[:i]...)
			cand = append(cand, xs[i+1:]...)
			out = append(out, cand)
		}
	}
	for i, s := range xs {
		for _, ss := range ShrinkString(s) {
			if ss == "" {
				continue
			}
			cand := append([]string(nil), xs...)
			cand[i] = ss
			out = append(out, cand)
		}
	}
	return out
}

// AssertValidUTF8 checks that s contains no broken UTF-8 sequences.
func AssertValidUTF8(s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("invalid UTF-8 string: %q", s)
	}
	return nil
}
