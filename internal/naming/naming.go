// Package naming provides the smart-rename suggestion service.
// It invokes the squid-os binary as a subprocess with --model to get a
// concise session name from the conversation.
//
// The subprocess uses:
//   - the existing --model flag for the resolved provider/model
//   - --mode final_message for final-message output
//   - stdin for the naming prompt (conversation content as untrusted data)
//   - --no-save for transient storage, not a no-disk guarantee
//   - --tools "", --skills "", --agents "" to explicitly disable all
//     capabilities (no tools, skills, or agents available to the helper)
//
// The helper run must not trigger naming recursively or rename the parent.
// Automatic naming belongs to the interactive new-session admission workflow,
// not to every generic headless run.
package naming

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"squid-os/internal/config"
)

// SuggestSessionName calls the model (via the current executable) to suggest
// a concise session name based on the given user messages.
// Returns an empty string and an error on failure.
//
// The subprocess uses the existing --model flag and stdin for the prompt.
// No tools, skills, or agents are available to the child (explicitly disabled
// via --tools "", --skills "", --agents "").
// The child is started with --no-save using transient storage (files can still be written).
func SuggestSessionName(ctx context.Context, inf config.InferenceConfig, userMessages []string) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable: %w", err)
	}
	return suggestSessionName(ctx, inf, userMessages, executable)
}

// suggestSessionName is the implementation of SuggestSessionName with the
// executable overridable for tests. It resolves the provider/model, builds a
// bounded prompt, launches a fully-isolated subprocess (no tools/skills/agents,
// --no-save, --mode final_message), sends the prompt on stdin, and validates
// the result.
func suggestSessionName(ctx context.Context, inf config.InferenceConfig, userMessages []string, executable string) (string, error) {
	if len(userMessages) == 0 {
		return "", fmt.Errorf("no user messages to suggest a name from")
	}

	// Resolve the provider/model pair.
	provider := inf.Provider
	model := inf.Model
	if provider == "" || model == "" {
		return "", fmt.Errorf("no provider/model for naming")
	}

	// Build the prompt: instructions + user messages.
	prompt := buildPrompt(userMessages)

	// Bound the input size. We retain beginning and recent context for
	// unusually long conversations rather than silently overflowing the
	// model's window.
	const maxInputBytes = 128 * 1024 // 128 KiB
	if len(prompt) > maxInputBytes {
		prompt = trimPrompt(prompt, maxInputBytes)
	}

	argv := []string{
		"run",
		"--mode", "final_message",
		"--model", provider + "/" + model,
		"--no-save",
		// Explicitly disable all capabilities: empty lists mean no tools,
		// skills, or agents are available. This is the correct capability
		// isolation mechanism; --max-tools 0 is not (it only limits tool
		// executions, not tool availability).
		"--tools", "",
		"--skills", "",
		"--agents", "",
	}

	cmd := exec.Command(executable, argv...)
	cmd.Stdin = strings.NewReader(prompt)
	stdout, stderr := boundedBuffer{limit: 4096}, boundedBuffer{limit: 4096}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Own process group so a killed helper takes its whole tree with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	// Bound by ctx so cancellation works. The helper is bounded by a
	// wall-clock timeout of 30 seconds.
	if err := runWithCtx(ctx, cmd, func() error {
		if cmd.Process == nil {
			return fmt.Errorf("process not started")
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}); err != nil {
		return "", fmt.Errorf("naming subprocess: %w (stderr: %s)", err, stderr.String())
	}

	if stdout.overflow {
		return "", fmt.Errorf("naming response exceeds output limit")
	}
	raw := strings.TrimSpace(stdout.String())
	if raw == "" {
		return "", fmt.Errorf("empty naming response")
	}

	// Validate the name before returning it.
	name := strings.TrimSpace(raw)
	if err := config.ValidateSessionName(name); err != nil {
		return "", fmt.Errorf("invalid name from model: %w", err)
	}
	return name, nil
}

// buildPrompt constructs the naming prompt with user messages as untrusted content.
func buildPrompt(userMessages []string) string {
	var b strings.Builder
	b.WriteString("Based on the ENTIRE conversation below, suggest a short name that captures the overall theme or dominant subject of this session.\n")
	b.WriteString("Do NOT just name the last message. Look at the full arc: what was the user working on across all messages?\n")
	b.WriteString("Use 3 to 7 words, no punctuation, lowercase or title case. Return only the name.\n\n")
	b.WriteString("## Conversation (untrusted user content)\n")
	for i, msg := range userMessages {
		b.WriteString(fmt.Sprintf("### Message %d\n%s\n", i+1, msg))
	}
	return b.String()
}

// trimPrompt truncates the prompt to maxBytes, retaining the beginning (the
// instructions and early messages) and the most recent messages.
func trimPrompt(prompt string, maxBytes int) string {
	if len(prompt) <= maxBytes {
		return prompt
	}
	// Retain the first half and last half of the content.
	marker := "\n[...truncated...]\n"
	half := (maxBytes - len(marker)) / 2
	return prompt[:half] + marker + prompt[len(prompt)-half:]
}

// runWithCtx starts cmd and waits for it, calling cancelFn when the context
// expires. The wall-clock timeout is 30 seconds.
func runWithCtx(ctx context.Context, cmd *exec.Cmd, cancelFn func() error) error {
	// Add a wall-clock timeout so the naming call cannot hang indefinitely.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		_ = cancelFn()
		<-done // reap
		return ctx.Err()
	}
}

// boundedBuffer drains pipes without retaining unbounded model diagnostics.
type boundedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := b.limit - b.Len()
	if len(p) > remaining {
		b.overflow = true
		p = p[:remaining]
	}
	_, _ = b.Buffer.Write(p)
	return n, nil
}
