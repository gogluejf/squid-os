package app

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"squid-os/internal/chat"
)

func TestStreamBatchPreservesOrderAndFlushesDone(t *testing.T) {
	events := []chat.StreamEvent{{Text: "hello"}, {Thinking: "thinking", InThinking: true}, {ToolCallDelta: "{}", ToolCallIdx: 1}, {Done: true}}
	ch := make(chan chat.StreamEvent, len(events))
	for _, event := range events {
		ch <- event
	}
	got := waitForStreamEvent(ch)().(streamBatchMsg)
	if !reflect.DeepEqual([]chat.StreamEvent(got), events) {
		t.Fatalf("events changed: %#v", got)
	}
}

func TestStreamBatchFlushesError(t *testing.T) {
	want := errors.New("stream failed")
	ch := make(chan chat.StreamEvent, 1)
	ch <- chat.StreamEvent{Error: want}
	got := waitForStreamEvent(ch)().(streamBatchMsg)
	if len(got) != 1 || got[0].Error != want {
		t.Fatalf("error lost: %#v", got)
	}
}

func TestStreamBatchFlushesClosedChannel(t *testing.T) {
	ch := make(chan chat.StreamEvent, 1)
	ch <- chat.StreamEvent{Text: "last text"}
	close(ch)
	got := waitForStreamEvent(ch)().(streamBatchMsg)
	if len(got) != 2 || got[0].Text != "last text" || !got[1].Done {
		t.Fatalf("closure lost: %#v", got)
	}
}

func TestStreamBatchFlushesAfterInterval(t *testing.T) {
	ch := make(chan chat.StreamEvent, 1)
	ch <- chat.StreamEvent{Text: "hello"}
	start := time.Now()
	got := waitForStreamEvent(ch)().(streamBatchMsg)
	if len(got) != 1 || time.Since(start) < streamRenderInterval {
		t.Fatal("batch flushed early")
	}
}

func TestStreamBatchIsBounded(t *testing.T) {
	ch := make(chan chat.StreamEvent, maxStreamBatchSize+1)
	for i := 0; i < cap(ch); i++ {
		ch <- chat.StreamEvent{Text: "x"}
	}
	got := waitForStreamEvent(ch)().(streamBatchMsg)
	if len(got) != maxStreamBatchSize || len(ch) != 1 {
		t.Fatal("batch limit not respected")
	}
}
