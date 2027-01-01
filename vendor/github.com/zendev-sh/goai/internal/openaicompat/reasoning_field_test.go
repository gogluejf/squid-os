package openaicompat

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/zendev-sh/goai/internal/sse"
	"github.com/zendev-sh/goai/provider"
)

// vLLM 0.36 renamed the wire field from `reasoning_content` to `reasoning`.
// Both spellings must surface as ChunkReasoning.
func TestParseStreamReasoningFieldNames(t *testing.T) {
	cases := map[string]string{
		"new `reasoning`":       `"reasoning":"We need answer: 4."`,
		"legacy `reasoning_content`": `"reasoning_content":"We need answer: 4."`,
	}
	for name, field := range cases {
		t.Run(name, func(t *testing.T) {
			raw := strings.Join([]string{
				`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant",` + field + `},"finish_reason":null}]}`,
				`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"4"},"finish_reason":"stop"}]}`,
			}, "\n")
			var sb strings.Builder
			for _, l := range strings.Split(raw, "\n") {
				sb.WriteString("data: " + l + "\n\n")
			}
			sb.WriteString("data: [DONE]\n\n")
			out := make(chan provider.StreamChunk, 16)
			go ParseStream(context.Background(), sse.NewScanner(bytes.NewReader([]byte(sb.String()))), out)
			var got []provider.StreamChunk
			for c := range out {
				got = append(got, c)
			}
			var reasoning, text string
			for _, c := range got {
				switch c.Type {
				case provider.ChunkReasoning:
					reasoning += c.Text
				case provider.ChunkText:
					text += c.Text
				}
			}
			if reasoning != "We need answer: 4." {
				t.Errorf("reasoning = %q, want %q (chunks: %#v)", reasoning, "We need answer: 4.", got)
			}
			if text != "4" {
				t.Errorf("text = %q, want %q", text, "4")
			}
		})
	}
}

func TestParseResponseReasoningFieldNames(t *testing.T) {
	for name, body := range map[string]string{
		"new `reasoning`":       `{"id":"c2","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"4","reasoning":"new field"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		"legacy `reasoning_content`": `{"id":"c3","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"4","reasoning_content":"old field"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
	} {
		t.Run(name, func(t *testing.T) {
			res, err := ParseResponse([]byte(body))
			if err != nil {
				t.Fatal(err)
			}
			if res.Text != "4" {
				t.Errorf("Text = %q, want %q", res.Text, "4")
			}
			if res.Reasoning == "" {
				t.Errorf("Reasoning empty for %s", name)
			}
		})
	}
}
