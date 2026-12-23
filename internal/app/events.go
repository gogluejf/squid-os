package app

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"squid-os/internal/chat"
	"squid-os/internal/chat/provider"
)

// streamEventMsg wraps a StreamEvent for the Bubble Tea message loop
type streamEventMsg chat.StreamEvent

// uiTickMsg fires periodically to keep the UI fresh.
// While streaming: 200ms (live timer animation).
// When idle: 2s (footer git shortstat refresh).
type uiTickMsg struct{}

// uiTickCmd schedules the next tick at the appropriate interval.
func uiTickCmd(streaming bool) tea.Cmd {
	interval := 2 * time.Second
	if streaming {
		interval = 200 * time.Millisecond
	}
	return tea.Tick(interval, func(_ time.Time) tea.Msg {
		return uiTickMsg{}
	})
}

// contextRefreshMsg silently updates the context window from a background scan
type contextRefreshMsg struct {
	models []provider.ModelEntry
}

// streamBatchMsg delivers a short burst in one UI update, preserving event order.
type streamBatchMsg []chat.StreamEvent

const streamRenderInterval = 50 * time.Millisecond
const maxStreamBatchSize = 256

// waitForStreamEvent waits for the first event, then collects up to 50 ms of
// events. Completion, errors, and channel closure flush without waiting.
func waitForStreamEvent(ch <-chan chat.StreamEvent) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-ch
		if !ok {
			return streamBatchMsg{{Done: true}}
		}
		events := streamBatchMsg{event}
		timer := time.NewTimer(streamRenderInterval)
		defer timer.Stop()
		for len(events) < maxStreamBatchSize {
			last := events[len(events)-1]
			if last.Done || last.Error != nil {
				break
			}
			select {
			case event, ok := <-ch:
				if !ok {
					return append(events, chat.StreamEvent{Done: true})
				}
				events = append(events, event)
			case <-timer.C:
				return events
			}
		}
		return events
	}
}

// toolEventMsg wraps a ToolEvent for the Bubble Tea message loop.
type toolEventMsg chat.ToolEvent

// waitForToolEvent blocks on the tool-execution channel and returns the next
// event as a Tea message. It runs in a Bubble Tea command goroutine, so slow
// tools never block the UI event loop.
func waitForToolEvent(ch <-chan chat.ToolEvent) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-ch
		if !ok {
			return toolEventMsg(chat.ToolEvent{Type: chat.ToolEventError, Error: fmt.Errorf("tool execution ended unexpectedly")})
		}
		return toolEventMsg(event)
	}
}
