package app

import (
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

func TestTextareaVisualRowsCountsHardAndSoftLines(t *testing.T) {
	if got := textareaVisualRows("short\nshort", 20); got != 2 {
		t.Fatalf("hard rows = %d, want 2", got)
	}
	long := strings.Repeat("word ", 12)
	got := textareaVisualRows(long+"\nshort", 20)
	if got <= 2 {
		t.Fatalf("visual rows = %d, want soft wraps plus hard line", got)
	}
}

func TestAutoSizeTextareaUsesVisualRows(t *testing.T) {
	m := newCompletionTestModel(t, nil, nil)
	m.width = 32
	m.recalcLayout()
	m.textarea.SetValue(strings.Repeat("wrapped words ", 12))
	m.autoSizeTextarea()

	want := textareaVisualRows(m.textarea.Value(), m.textarea.Width())
	if want < 3 {
		t.Fatalf("test input did not wrap: %d rows", want)
	}
	if m.textarea.Height() != want {
		t.Fatalf("textarea height = %d, want visual rows %d", m.textarea.Height(), want)
	}
}

func TestAutoSizeTextareaCapsVisualRows(t *testing.T) {
	m := newCompletionTestModel(t, nil, nil)
	m.width = 20
	m.recalcLayout()
	m.textarea.SetValue(strings.Repeat("verylongword ", 100))
	m.autoSizeTextarea()
	if m.textarea.Height() != m.textarea.MaxHeight {
		t.Fatalf("height = %d, want cap %d", m.textarea.Height(), m.textarea.MaxHeight)
	}
}

func TestAutoSizeTextareaPreservesScrolledOffset(t *testing.T) {
	m := newCompletionTestModel(t, nil, nil)
	m.width = 32
	m.height = 30
	m.recalcLayout()
	m.viewport.SetContent(strings.Repeat("chat line\n", 100))
	m.viewport.SetYOffset(20)

	m.textarea.SetValue(strings.Repeat("wrapped words ", 12))
	m.autoSizeTextarea()

	if m.viewport.YOffset != 20 {
		t.Fatalf("viewport offset = %d, want 20", m.viewport.YOffset)
	}
}

func TestAutoSizeTextareaKeepsBottomFollow(t *testing.T) {
	m := newCompletionTestModel(t, nil, nil)
	m.width = 32
	m.height = 30
	m.recalcLayout()
	m.viewport.SetContent(strings.Repeat("chat line\n", 100))
	m.viewport.GotoBottom()

	m.textarea.SetValue(strings.Repeat("wrapped words ", 12))
	m.autoSizeTextarea()

	if !m.viewport.AtBottom() {
		t.Fatalf("viewport offset = %d, want bottom", m.viewport.YOffset)
	}
}

// Inline is a high-bit style flag and must survive on 32-bit architectures.
func TestInlineStyleFlagsAcrossArchitectures(t *testing.T) {
	base := lipgloss.NewStyle().BorderStyle(lipgloss.RoundedBorder()).Padding(0, 1).Inline(true)
	for _, s := range []lipgloss.Style{base, lipgloss.NewStyle().Inherit(base)} {
		if !s.GetInline() {
			t.Fatal("inline flag lost")
		}
		if got := ansi.Strip(s.Render("hello")); got != "hello" {
			t.Fatalf("inline render = %q", got)
		}
		if s.Inline(false).GetInline() {
			t.Fatal("inline flag not cleared")
		}
	}
}

func TestBorderedTextareaShowsTypedText(t *testing.T) {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Focus()
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.FocusedStyle.Base = lipgloss.NewStyle().BorderStyle(lipgloss.RoundedBorder()).Padding(0, 1)
	ta.SetWidth(60)
	ta.SetHeight(2)
	ta.SetValue("hello")
	got := ansi.Strip(ta.View())
	if !strings.Contains(got, "hello") {
		t.Fatalf("typed text hidden: %q", got)
	}
	if strings.Count(got, "╭") != 1 {
		t.Fatalf("nested borders: %q", got)
	}
}
