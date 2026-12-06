package openai

import (
	"encoding/json"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// Repro E2: relay/channel/openai/chat_stop.go:24, 65, 99-109, 135
// `f.hit` is a single shared bool across all choices. When choice 0 hits a stop
// sequence, choice 1's subsequent chunks are deleted AND choice 1's buffered
// tail is never flushed by InjectTail — silently truncating choice 1 even though
// choice 1 never contained any stop sequence.
func TestDomainE2_ChatStopFilter_SharedHitCorruptsOtherChoice(t *testing.T) {
	f := newChatStopFilter(stopTestInfo([]string{"END"}))

	// Chunk 1: both choices emit text; neither hits stop yet.
	c1 := f.FilterChunk(`{"choices":[{"index":0,"delta":{"content":"A1"}},{"index":1,"delta":{"content":"B1"}}]}`)
	// Chunk 2: choice 0 hits "END"; choice 1 has normal text "B2345" (no stop).
	c2 := f.FilterChunk(`{"choices":[{"index":0,"delta":{"content":"END"}},{"index":1,"delta":{"content":"B2345"}}]}`)
	// Chunk 3: finish frame
	c3 := f.FilterChunk(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"},{"index":1,"delta":{},"finish_reason":"stop"}]}`)
	c3 = f.InjectTail(c3)

	var choice1Got string
	for _, frame := range []string{c1, c2, c3} {
		var parsed struct {
			Choices []struct {
				Index int `json:"index"`
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(frame), &parsed); err != nil {
			t.Fatalf("unmarshal frame failed: %v", err)
		}
		for _, ch := range parsed.Choices {
			if ch.Index == 1 {
				choice1Got += ch.Delta.Content
			}
		}
	}

	// Expected for choice 1: "B1B2345". Actual: "" (100% wiped due to shared f.hit!).
	if choice1Got == "B1B2345" {
		t.Fatalf("expected counterexample truncation of choice 1, but got full text %q", choice1Got)
	}
	t.Logf("CONFIRMED E2 COUNTEREXAMPLE: choice 0 hit 'END' -> choice 1 expected 'B1B2345' but got %q (f.hit=%v)", choice1Got, f.hit)
}

// Repro E3: relay/channel/openai/chat_stop.go:95-96, 113
// FilterChunk indexes `f.bufs` using array position `key.Int()` instead of
// `choice.Get("index").Int()`. When SSE frames carry one choice per frame
// (standard OpenAI n>1 format), choice 0 and choice 1 share f.bufs[0],
// causing cross-choice text corruption and phantom stop-sequence hits.
func TestDomainE3_ChatStopFilter_ArrayPosVsChoiceIndexContamination(t *testing.T) {
	f := newChatStopFilter(stopTestInfo([]string{"END"}))

	// Frame 1: choice 0 ends with "E" (no stop)
	f1 := f.FilterChunk(`{"choices":[{"index":0,"delta":{"content":"hello E"}}]}`)
	// Frame 2: choice 1 starts with "ND world" (no stop in choice 1!)
	f2 := f.FilterChunk(`{"choices":[{"index":1,"delta":{"content":"ND world"}}]}`)

	if !f.hit {
		t.Fatalf("expected counterexample phantom cross-choice hit (choice 0 'E' + choice 1 'ND' = 'END'), f1=%s f2=%s", f1, f2)
	}
	t.Logf("CONFIRMED E3 COUNTEREXAMPLE: choice 0 ('hello E') + choice 1 ('ND world') aliased into f.bufs[0] -> phantom stop hit! f1=%s f2=%s", f1, f2)
}

// Repro E4: relay/channel/openai/chat_stop.go:134-160 & relay-openai.go:130-158
// In relay-openai.go, `lastStreamData` is NOT flushed to the client until after
// `InjectTail(lastStreamData)` runs. When the final SSE frame carries delta.content
// (e.g., single-chunk response or final content+finish_reason frame), `FilterChunk`
// writes the emitted prefix into `lastStreamData`'s `choices.0.delta.content`, and
// `InjectTail` then overwrites `choices.0.delta.content` with `tail` via `sjson.Set`,
// permanently losing the emitted prefix.
func TestDomainE4_ChatStopFilter_InjectTailOverwritesLastChunkContent(t *testing.T) {
	f := newChatStopFilter(stopTestInfo([]string{"END"})) // hold = 2

	// Simulate relay-openai.go:130-158 on a 1-frame stream containing "hello" (no stop word).
	frame := `{"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":"stop"}]}`
	lastStreamData := f.FilterChunk(frame) // sets delta.content = "hel", buffers "lo"
	lastStreamData = f.InjectTail(lastStreamData) // overwrites delta.content = "lo"!

	got := mustContent(t, lastStreamData)
	if got == "hello" {
		t.Fatalf("expected counterexample content loss, but got full content %q", got)
	}
	if got != "lo" {
		t.Fatalf("expected overwritten tail 'lo', got %q (raw=%s)", got, lastStreamData)
	}
	t.Logf("CONFIRMED E4 COUNTEREXAMPLE: upstream content='hello' (no stop) -> client received %q ('hel' permanently lost!)", got)
}

// Verification E5 (Model Artifact): relay/common/relay_info.go:85-119
// Direct call with "" wipes content, but production ingress ParseStopSequences strips "".
func TestDomainE5_EmptyStopGuardModelArtifact(t *testing.T) {
	// 1. Component-level behavior if "" were ever passed directly:
	trimmed, hit := trimChatStopContent("hello", []string{""})
	if !hit || trimmed != "" {
		t.Fatalf("expected direct empty stop to cut at 0, got trimmed=%q hit=%v", trimmed, hit)
	}
	// 2. Production ingress guard strips empty strings:
	parsed := relaycommon.ParseStopSequences([]any{"", "END"})
	if len(parsed) != 1 || parsed[0] != "END" {
		t.Fatalf("expected ParseStopSequences to strip empty string, got %v", parsed)
	}
	t.Logf("VERIFIED E5 MODEL ARTIFACT: direct empty stop cuts at 0, but ingress ParseStopSequences strips empty strings -> %v", parsed)
}
