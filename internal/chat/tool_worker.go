package chat

import (
	"context"
	"fmt"
)

// ToolEventType identifies a single tool-execution event emitted by StartToolExec.
type ToolEventType int

const (
	ToolEventRunning ToolEventType = iota
	ToolEventFinished
	ToolEventNeedAuth
	ToolEventDone
	ToolEventError
	ToolEventCancelled
)

// ToolEvent is one step of the tool-execution loop. The worker goroutine owns
// all session mutation; consumers only read these immutable snapshots and
// never call ExecuteTools concurrently with the worker.
type ToolEvent struct {
	Type          ToolEventType
	Error         error
	CancelMessage string
	MsgIdx        int
	ToolIndex     int
	NextIndex     int
	AuthRequest   *AuthRequest
	// AppendedUserMsgID / AppendedUserMsgIdx identify the user message the
	// worker already appended to the session (authorization instructions).
	// Consumers must NOT append it again; use the index for render
	// invalidation. Empty ID / -1 means no instruction was captured.
	AppendedUserMsgID  string
	AppendedUserMsgIdx int
	LoadedSkill        string
	// AgentName is set on ToolEventRunning for agent tool calls (call_agent /
	// inline_agent) BEFORE execution starts — the voice alert "I sent a
	// sub-agent working on it" needs it at pre-execution time, when
	// ToolEventRunning fires (ToolEventDone would be too late: by then the
	// child may already be running and the user wants the heads-up NOW).
	AgentName string
}

// StartToolExec runs the ExecuteTools loop in a background goroutine so slow
// tools (bash, agents, network) never block the caller — in the TUI this keeps
// the Bubble Tea event loop alive while a command runs.
//
// The loop mirrors RunLoop's inline tool handling: it executes pending tools,
// pauses on ToolEventNeedAuth (the consumer must restart via ResumeToolExec
// with an AuthDecision), appends captured user text, and finishes with
// ToolEventDone or ToolEventError.
func StartToolExec(ctx context.Context, s *Session, opts ToolExecOptions) <-chan ToolEvent {
	out := make(chan ToolEvent, 64)
	release, err := s.retainWorker()
	if err != nil {
		out <- ToolEvent{Type: ToolEventError, Error: err}
		close(out)
		return out
	}
	go func() {
		defer release()
		defer close(out)
		msgIdx := opts.MsgIdx
		decision := opts.Decision
		for {
			// Cooperative cancellation: checked between tools. A cancel that
			// lands mid-tool still kills the child via its derived turn context
			// (bash timeout / process group); this stops the loop from starting
			// the next tool after that and finalizes the remaining entries so
			// none stay pending/running in the persisted message.
			if ctx.Err() != nil {
				s.Stream.MarkCancelled("tool execution aborted by user")
				finalizeCancelledTools(s, msgIdx, opts.Checkpoint)
				out <- ToolEvent{Type: ToolEventCancelled, CancelMessage: "tool execution aborted", MsgIdx: msgIdx}
				return
			}
			res := ExecuteTools(s, ToolExecOptions{
				Decision:   decision,
				MsgIdx:     msgIdx,
				Checkpoint: opts.Checkpoint,
			})
			decision = nil
			if res.Error != nil {
				out <- ToolEvent{Type: ToolEventError, Error: res.Error, MsgIdx: res.MsgIdx, ToolIndex: res.ToolIndex}
				return
			}
			switch res.Action {
			case ToolExecNeedAuth:
				out <- ToolEvent{Type: ToolEventNeedAuth, MsgIdx: res.MsgIdx, ToolIndex: res.ToolIndex, AuthRequest: res.AuthRequest}
				return
			case ToolExecContinue:
				out <- ToolEvent{Type: ToolEventRunning, MsgIdx: res.MsgIdx, ToolIndex: res.ToolIndex, NextIndex: res.NextIndex, LoadedSkill: res.LoadedSkill, AgentName: res.AgentName}
				msgIdx = res.MsgIdx
			case ToolExecDone:
				if res.Cancelled {
					s.Stream.MarkCancelled("tool execution aborted by user")
					out <- ToolEvent{Type: ToolEventCancelled, CancelMessage: "tool execution aborted", MsgIdx: res.MsgIdx}
					return
				}
				var appendedID string
				appendedIdx := -1
				if res.CapturedUserText != "" {
					appendedID = nextMessageID(s)
					s.Append(NewUserMessage(appendedID, res.CapturedUserText))
					appendedIdx = len(s.Doc.Messages) - 1
				}
				s.Stream.Reset()
				out <- ToolEvent{Type: ToolEventDone, MsgIdx: res.MsgIdx, ToolIndex: res.ToolIndex, NextIndex: res.NextIndex, AppendedUserMsgID: appendedID, AppendedUserMsgIdx: appendedIdx, LoadedSkill: res.LoadedSkill, AgentName: res.AgentName}
				return
			default:
				out <- ToolEvent{Type: ToolEventError, Error: fmt.Errorf("unexpected tool action %d", res.Action)}
				return
			}
		}
	}()
	return out
}

// ResumeToolExec continues a paused tool-execution loop after the consumer has
// collected an authorization decision for the pending ToolEventNeedAuth.
func ResumeToolExec(ctx context.Context, s *Session, opts ToolExecOptions, decision *AuthDecision) <-chan ToolEvent {
	opts.Decision = decision
	return StartToolExec(ctx, s, opts)
}
