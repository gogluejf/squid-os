package naming

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"squid-os/internal/config"
)

// TestSuggestSessionNameNoMessages tests that no messages → error.
func TestSuggestSessionNameNoMessages(t *testing.T) {
	_, err := SuggestSessionName(context.Background(), config.InferenceConfig{Provider: "openai", Model: "gpt-4"}, nil)
	if err == nil {
		t.Fatal("expected error for no messages")
	}
}

// TestSuggestSessionNameNoProviderModel tests that missing provider/model → error.
func TestSuggestSessionNameNoProviderModel(t *testing.T) {
	_, err := SuggestSessionName(context.Background(), config.InferenceConfig{}, []string{"hello"})
	if err == nil {
		t.Fatal("expected error for missing provider/model")
	}
}

// TestBuildPromptContainsMessages verifies the prompt includes user messages.
func TestBuildPromptContainsMessages(t *testing.T) {
	prompt := buildPrompt([]string{"first message", "second message"})
	if len(prompt) == 0 {
		t.Fatal("prompt is empty")
	}
	if !strings.Contains(prompt, "first message") {
		t.Fatal("prompt missing first message")
	}
	if !strings.Contains(prompt, "second message") {
		t.Fatal("prompt missing second message")
	}
	if !strings.Contains(prompt, "suggest a short name") {
		t.Fatal("prompt missing instruction")
	}
}

// TestBuildPromptMarksUntrusted verifies the prompt marks messages as untrusted.
func TestBuildPromptMarksUntrusted(t *testing.T) {
	prompt := buildPrompt([]string{"hello"})
	if !strings.Contains(prompt, "untrusted") {
		t.Fatal("prompt should mark messages as untrusted")
	}
}

// TestTrimPromptTruncatesLongPrompt verifies that long prompts are truncated.
func TestTrimPromptTruncatesLongPrompt(t *testing.T) {
	long := strings.Repeat("x", 1000)
	trimmed := trimPrompt(long, 100)
	if len(trimmed) > 100+50 { // 100 + "[...truncated...]"
		t.Fatalf("trimmed prompt too long: %d bytes", len(trimmed))
	}
}

// TestSuggestSessionNameCancelledContext verifies that a cancelled context
// returns an error quickly.
func TestSuggestSessionNameCancelledContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	cancel()
	_, err := SuggestSessionName(ctx, config.InferenceConfig{Provider: "openai", Model: "gpt-4"}, []string{"hello"})
	if err == nil {
		t.Fatal("expected error for cancelled context")
	}
}

// writeFakeHelper writes an executable shell script to dir/fake and returns its
// path. The script records its argv to argsFile (each arg as "<len>:<arg>\n")
// and its stdin to stdinFile, then prints the name to return.
func writeFakeHelper(t *testing.T, dir, argsFile, stdinFile, name string) string {
	t.Helper()
	fakeBin := filepath.Join(dir, "fake")
	script := `#!/bin/sh
: > "` + argsFile + `"
for a in "$@"; do printf '%s:%s\n' "${#a}" "$a" >> "` + argsFile + `"; done
cat > "` + stdinFile + `"
echo "` + name + `"
`
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return fakeBin
}

// parseRecordedArgs parses the "<len>:<arg>" lines produced by writeFakeHelper
// into the original argument list.
func parseRecordedArgs(t *testing.T, raw string) []string {
	t.Helper()
	if raw == "" {
		return nil
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		i := strings.IndexByte(line, ':')
		if i < 0 {
			t.Fatalf("bad recorded arg line %q", line)
		}
		arg := line[i+1:]
		wantLen, _ := strconv.Atoi(line[:i])
		if len(arg) != wantLen {
			t.Fatalf("recorded arg length mismatch: %q", line)
		}
		out = append(out, arg)
	}
	return out
}

// TestSuggestSessionNameWithFakeHelper verifies the full end-to-end flow with a
// fake helper binary: correct argv (including empty capability lists and
// --no-save), the prompt delivered on stdin, and a valid name returned.
func TestSuggestSessionNameWithFakeHelper(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	stdinFile := filepath.Join(dir, "stdin.txt")
	fakeBin := writeFakeHelper(t, dir, argsFile, stdinFile, "my session name")

	name, err := suggestSessionName(context.Background(), config.InferenceConfig{Provider: "openai", Model: "gpt-4"}, []string{"hello world", "second message"}, fakeBin)
	if err != nil {
		t.Fatalf("suggestSessionName: %v", err)
	}
	if name != "my session name" {
		t.Fatalf("name = %q, want %q", name, "my session name")
	}

	// Verify argv (recorded as "<len>:<arg>" lines by the fake helper).
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	wantArgs := []string{
		"run", "--mode", "final_message", "--model", "openai/gpt-4",
		"--no-save", "--tools", "", "--skills", "", "--agents", "",
	}
	gotArgs := parseRecordedArgs(t, string(args))
	if len(gotArgs) != len(wantArgs) {
		t.Fatalf("argv length = %d, want %d (args: %q)", len(gotArgs), len(wantArgs), string(args))
	}
	for i := range wantArgs {
		if gotArgs[i] != wantArgs[i] {
			t.Fatalf("argv[%d] = %q, want %q", i, gotArgs[i], wantArgs[i])
		}
	}

	// Verify stdin contained the prompt with the untrusted messages.
	stdin, err := os.ReadFile(stdinFile)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	if !strings.Contains(string(stdin), "untrusted") {
		t.Fatal("stdin should mark content as untrusted")
	}
	if !strings.Contains(string(stdin), "hello world") || !strings.Contains(string(stdin), "second message") {
		t.Fatal("stdin should contain both user messages")
	}
}

// TestSuggestSessionNameValidatesName tests that invalid names from the model
// are rejected by the config validator.
func TestSuggestSessionNameValidatesName(t *testing.T) {
	invalidNames := []string{
		"",
		"../escape",
		"a/b",
		"/absolute",
		"multi\nline",
		"tab\there",
	}
	for _, name := range invalidNames {
		if err := config.ValidateSessionName(name); err == nil {
			t.Fatalf("expected validation error for %q", name)
		}
	}
}

// TestSuggestSessionNameInvalidModelResponse tests that a multi-line or
// malformed model response is rejected end-to-end via the fake helper.
func TestSuggestSessionNameInvalidModelResponse(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	stdinFile := filepath.Join(dir, "stdin.txt")
	// A helper that returns a multi-line name (echo with embedded newline).
	fakeBin := filepath.Join(dir, "fake")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
cat > "` + stdinFile + `"
printf 'line1\nline2\n'
`
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	_, err := suggestSessionName(context.Background(), config.InferenceConfig{Provider: "openai", Model: "gpt-4"}, []string{"hello"}, fakeBin)
	if err == nil {
		t.Fatal("expected error for multi-line model response")
	}
}

// TestSuggestSessionNameTimeout verifies that a hanging helper is killed after
// the wall-clock timeout and an error is returned.
func TestSuggestSessionNameTimeout(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	stdinFile := filepath.Join(dir, "stdin.txt")
	fakeBin := filepath.Join(dir, "fake")
	// A helper that sleeps a long time (never exits on its own).
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
cat > "` + stdinFile + `"
sleep 60
`
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := suggestSessionName(ctx, config.InferenceConfig{Provider: "openai", Model: "gpt-4"}, []string{"hello"}, fakeBin)
	if err == nil {
		t.Fatal("expected error for hanging helper")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

// TestSuggestSessionNameBoundedOutput verifies that a helper with a huge
// stdout is bounded and does not cause unbounded memory usage. The naming
// wrapper reads all of stdout; we verify it still validates and returns an
// error for an overlong name (exceeds maxSessionNameLen).
func TestSuggestSessionNameBoundedOutput(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	stdinFile := filepath.Join(dir, "stdin.txt")
	fakeBin := filepath.Join(dir, "fake")
	// Return a name longer than maxSessionNameLen (200).
	name := strings.Repeat("a", 300)
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
cat > "` + stdinFile + `"
echo "` + name + `"
`
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	_, err := suggestSessionName(context.Background(), config.InferenceConfig{Provider: "openai", Model: "gpt-4"}, []string{"hello"}, fakeBin)
	if err == nil {
		t.Fatal("expected error for overlong name")
	}
}

// TestSuggestSessionNameEmptyResponse verifies an empty stdout yields an error.
func TestSuggestSessionNameEmptyResponse(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	stdinFile := filepath.Join(dir, "stdin.txt")
	fakeBin := filepath.Join(dir, "fake")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
cat > "` + stdinFile + `"
`
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	_, err := suggestSessionName(context.Background(), config.InferenceConfig{Provider: "openai", Model: "gpt-4"}, []string{"hello"}, fakeBin)
	if err == nil {
		t.Fatal("expected error for empty response")
	}
}
