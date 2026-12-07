package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/google/uuid"

	"squid-os/internal/media"
)

// CapabilityScope identifies where an effective capability was discovered.
type CapabilityScope string

const (
	CapabilityScopeGlobal    CapabilityScope = "global"
	CapabilityScopeWorkspace CapabilityScope = "workspace"
)

// CapabilityRef identifies one effective capability. Name is unique within a catalog.
type CapabilityRef struct {
	Scope CapabilityScope `json:"scope"`
	Name  string          `json:"name"`
}

// CapabilityPolicy is the persistent rule used to resolve an effective list.
type CapabilityPolicy struct {
	Mode      string   `json:"mode"` // "all" or "allowlist"
	Requested []string `json:"requested,omitempty"`
}

// Role constants — used for message filtering in buildAPI and rendering
const (
	PolicyModeAll       = "all"
	PolicyModeAllowlist = "allowlist"
)

const (
	RoleUser      = "user"      // user context (chat)
	RoleAssistant = "assistant" // model output
	RoleSynthetic = "synthetic" // inject synthetic messages as assistant message, those message are shaped by the app
	RoleSystem    = "system"    // system prompt loaded from file; included in API
	RoleInternal  = "internal"  // metadata visible to user; excluded from API
)

// TokenTally is the structured token overview persisted in session files
// and consumed by footer rendering, Analytics, and future APIs.
type TokenTally struct {
	Lifetime LifetimeTokenTally `json:"lifetime"`
	Context  ContextTokenTally  `json:"context"`
}

// LifetimeTokenTally holds cumulative input and output token breakdowns
// across all messages in the session.
type LifetimeTokenTally struct {
	Input  InputTokenTally  `json:"input"`
	Output OutputTokenTally `json:"output"`
	Total  int              `json:"total"`
}

// InputTokenTally breaks down input tokens by source.
type InputTokenTally struct {
	User            int `json:"user"`
	Attachment      int `json:"attachment"`      // media attachment estimates on user messages (images, PDFs, etc.)
	ToolAttachment  int `json:"tool_attachment"` // media produced by tools (e.g. inspect_media)
	ToolExecution   int `json:"tool_execution"`
	SystemPrompt    int `json:"system_prompt"`
	ToolDefinitions int `json:"tool_definitions"`
	Synthetic       int `json:"synthetic"`
	Total           int `json:"total"`
}

// OutputTokenTally breaks down output tokens by type.
type OutputTokenTally struct {
	Assistant int `json:"assistant"`
	Thinking  int `json:"thinking"`
	ToolCalls int `json:"tool_calls"`
	Total     int `json:"total"`
}

// ContextTokenTally holds exact next-request provider context token totals.
type ContextTokenTally struct {
	Raw              int `json:"raw"`
	RawInput         int `json:"raw_input"`
	RawOutput        int `json:"raw_output"`
	Compacted        int `json:"compacted"`
	CompactedInput   int `json:"compacted_input"`
	CompactedOutput  int `json:"compacted_output"`
	Saved            int `json:"saved"`
	SavedInstruction int `json:"saved_instruction"`
	SavedExecution   int `json:"saved_execution"`
	// ToolDefinitions is the request-body tool schema cost carried by internal
	// messages (tools0). It is part of Raw/Compacted but never compacted.
	ToolDefinitions int `json:"tool_definitions"`
}

// SessionIdentity holds immutable lineage fields for a session.
// Root sessions have ParentID and ParentToolCallID empty and Depth zero.
type SessionIdentity struct {
	ID               string `json:"id"`
	ParentID         string `json:"parent_id,omitempty"`
	RootID           string `json:"root_id"`
	ParentToolCallID string `json:"parent_tool_call_id,omitempty"`
	Depth            int    `json:"depth"`
}

// SessionDoc is the persisted session document.
// Identity holds lineage. Meta holds timestamps. Initial holds provenance. Config holds current runtime state.
// Pending holds desired next state (nil = nothing pending).
type SessionDoc struct {
	Identity    SessionIdentity           `json:"identity"`
	Meta        SessionMeta               `json:"meta"`
	Initial     SessionConfig             `json:"initial"`
	Config      SessionConfig             `json:"config"`
	Pending     *PendingConfig            `json:"pending,omitempty"`
	Messages    []Message                 `json:"messages"`
	Attachments []media.Attachment        `json:"attachments,omitempty"`
	TokenTally  *TokenTally               `json:"token_tally,omitempty"`
	FileState   map[string]FileStateEntry `json:"file_state,omitempty"`
}

// SessionMeta holds timestamps.
type SessionMeta struct {
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// SessionConfig is the single runtime configuration for a session.
// Used by runtime.Resolve, chat.NewSession, and persisted in SessionDoc.
type SessionConfig struct {
	AutoNameEligible bool                `json:"-"` // runtime-only: true if session should be auto-renamed
	Inference        InferenceConfig   `json:"inference"`
	SystemPromptFile string            `json:"system_prompt_file,omitempty"`
	Target           string            `json:"target,omitempty"` // "interactive" or "autonomous"
	AgentName        string            `json:"agent_name,omitempty"`
	AgentSystem      string            `json:"agent_system,omitempty"`
	ActiveSkill      string            `json:"active_skill,omitempty"`
	AuthMode         AuthorizationMode `json:"auth_mode,omitempty"`
	WorkingDir       string            `json:"working_dir,omitempty"`
	Tools            []string          `json:"tools,omitempty"`
	Skills           []CapabilityRef   `json:"skills,omitempty"`
	Agents           []CapabilityRef   `json:"agents,omitempty"`
	SkillPolicy      CapabilityPolicy  `json:"skill_policy"`
	AgentPolicy      CapabilityPolicy  `json:"agent_policy"`
	Memory           SessionMemory     `json:"memory,omitempty"`
	Name             string            `json:"name,omitempty"`
	// Persist indicates whether the session should be saved to disk.
	// When false, the session is transient (created with --no-save) and
	// will be cleaned up on the next startup — unless it is actively running.
	// The json tag has no omitempty so that the value is always written
	// explicitly to disk. This allows isNonPersistentSession() to
	// distinguish an explicit persist=false from a missing key (legacy
	// sessions that never set the field). Missing key → preserve (conservative).
	Persist           bool          `json:"persist"`
	Limits            SessionLimits `json:"limits,omitempty"`
	DebugEnabled      bool          `json:"debug_enabled,omitempty"`
	ContextCompaction bool          `json:"context_compaction"`
	MediaModel        string        `json:"media_model,omitempty"` // provider/model for media inspection
}

// PendingConfig holds desired next-state changes. Non-nil fields are pending.
type PendingConfig struct {
	Target      *string          `json:"target,omitempty"`
	Inference   *InferenceConfig `json:"inference,omitempty"`
	ActiveSkill *string          `json:"active_skill,omitempty"`
	Tools       *[]string        `json:"tools,omitempty"`
	Skills      *[]CapabilityRef `json:"skills,omitempty"`
	Agents      *[]CapabilityRef `json:"agents,omitempty"`
}

type InferenceConfig struct {
	Provider string         `json:"provider"`
	Model    string         `json:"model"`
	Thinking ThinkingConfig `json:"thinking"`
}

type SessionMemory struct {
	Namespace    string `json:"namespace,omitempty"`
	Path         string `json:"path,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

type SessionLimits struct {
	MaxSteps            int    `json:"max_steps,omitempty"`
	MaxTools            int    `json:"max_tools,omitempty"`
	MaxToolResultTokens int    `json:"max_tool_result_tokens,omitempty"`
	MaxAgentDepth       int    `json:"max_agent_depth,omitempty"`
	MaxTime             string `json:"max_time,omitempty"`
}

type ContentMetrics struct {
	Tokens               int   `json:"tokens,omitempty"`
	InferenceDuractionMs int64 `json:"inference_duration_ms,omitempty"`
	TimeToFirstTokenMs   int64 `json:"time_to_first_token_ms,omitempty"`
}

// File tracking constants
const (
	TraceRead   = "read"
	TraceWrite  = "write"
	TraceCreate = "create"
	TraceEdit   = "edit"
	TraceDelete = "delete"
)

// FileEntry tracks a single file affected by a tool call.
type FileEntry struct {
	Path       string    `json:"path"`
	Trace      string    `json:"trace"`
	Checksum   string    `json:"checksum"`
	ToolCallID string    `json:"tool_call_id,omitempty"`
	Time       time.Time `json:"time"`
	Diff       string    `json:"diff,omitempty"`
}

// FileStateEntry tracks the last known state of a file in a session/turn.
type FileStateEntry struct {
	Checksum   string    `json:"checksum"`
	Trace      string    `json:"trace"`
	ToolCallID string    `json:"tool_call_id,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type ToolCallEntry struct {
	ID   string `json:"id"`
	Type string `json:"type"`

	// Instruction: what the model requested
	Instruction struct {
		Name       string `json:"name"`
		Arguments  string `json:"arguments"`
		Tokens     int    `json:"tokens,omitempty"`
		DurationMs int64  `json:"duration_ms,omitempty"`
	} `json:"instruction"`

	// Execution: result of running the tool (empty if not yet executed)
	Execution struct {
		Status     string      `json:"status,omitempty"`
		Result     string      `json:"result,omitempty"`
		Error      string      `json:"error,omitempty"`
		Tokens     int         `json:"tokens,omitempty"`
		DurationMs int64       `json:"duration_ms"`
		Files      []FileEntry `json:"files,omitempty"`

		// ChildSessionID and ChildSessionName identify a delegated agent run.
		// Empty for non-agent tools.
		ChildSessionID   string `json:"child_session_id,omitempty"`
		ChildSessionName string `json:"child_session_name,omitempty"`

		// Attachments lists media this tool result produced (e.g. inspect_media).
		// BuildContext uses this to emit the synthetic multimodal message.
		Attachments []AttachmentRef `json:"attachments,omitempty"`
	} `json:"execution,omitempty"`
}

// AttachmentRef is a minimal reference to a session attachment stored on a
// message or tool result. It records which file is referenced and its estimated
// token cost. File facts (kind, mime, size, id) live in the session's
// Attachment registry (Doc.Attachments), keyed by the relative path.
type AttachmentRef struct {
	File   string `json:"file"`   // session-relative path, e.g. "media/abc123.png"
	Tokens int    `json:"tokens"` // estimated token cost for accounting
}

type Message struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`

	OutputTokens       int     `json:"output_tokens,omitempty"` // total output tokens for this message
	DurationTimeMs     int64   `json:"duration_ms,omitempty"`
	TimeToFirstTokenMs int64   `json:"time_to_first_token_ms,omitempty"`
	TokensPerSecond    float64 `json:"tok_per_sec,omitempty"`

	InputTokens int `json:"input_tokens"` // user message and execution tokens

	// Attachments lists the attachment references resolved for this message
	// at creation time. Populated for user messages that reference @file
	// attachments. BuildContext reads this instead of scanning message text.
	Attachments []AttachmentRef `json:"attachments,omitempty"`

	Text            string         `json:"text"`
	TextMetrics     ContentMetrics `json:"text_metrics,omitempty"`
	ThinkingText    string         `json:"thinking_text,omitempty"`
	ThinkingMetrics ContentMetrics `json:"thinking_metrics,omitempty"`

	ToolCalls       []ToolCallEntry `json:"tool_calls,omitempty"`
	ToolCallMetrics ContentMetrics  `json:"tool_call_metrics,omitempty"`

	SequenceStat *SequenceStat `json:"sequence_stat,omitempty"`

	StopReason string `json:"stop_reason,omitempty"`

	// Label is a human-readable label for synthetic/internal/system messages
	// (e.g. "Stream aborted by user", "System Prompt", "Tools Enabled").
	// Displayed as the primary title in the UI.
	Label string `json:"label,omitempty"`

	// Params is a key-value map of parameters for syntethic/system/internal messages.
	// they allow to provide second level metadata for the message, which can be used for display ( like tools with their params)
	// Rendered as styled chips next to the label, analogous to tool DisplayParam.
	// Not sent to the API — metadata only.
	Params map[string]string `json:"params,omitempty"`
}

// SessionInfo holds user-facing metadata for a persisted session.
// Name is empty until chat.json has been successfully written or loaded; it
// must not expose a provisional SessionDir name for an unsaved session.
type SessionInfo struct {
	Name    string
	ModTime time.Time
}

// TotalExecutionTokens sums the execution tokens across a slice of ToolCallEntry.
func TotalExecutionTokens(entries []ToolCallEntry) int {
	var total int
	for _, tc := range entries {
		total += tc.Execution.Tokens
	}
	return total
}

// NewSessionDoc creates a new empty session with independent initial/current config copies.
// The new session is a root: RootID equals ID, parent fields are empty, depth is zero.
func NewSessionDoc(cfg SessionConfig) SessionDoc {
	id := uuid.New().String()
	return NewSessionDocWithIdentity(cfg, SessionIdentity{
		ID:     id,
		RootID: id,
	})
}

// NewSessionDocWithIdentity creates a new empty session with the given identity.
// Used for delegated child sessions that have preallocated lineage.
func NewSessionDocWithIdentity(cfg SessionConfig, identity SessionIdentity) SessionDoc {
	now := time.Now().UTC().Format(time.RFC3339)
	return SessionDoc{
		Identity: identity,
		Meta: SessionMeta{
			CreatedAt: now,
			UpdatedAt: now,
		},
		Initial:  CloneSessionConfig(cfg),
		Config:   cfg,
		Messages: []Message{},
	}
}

func CloneSessionConfig(cfg SessionConfig) SessionConfig {
	cfg.Tools = append([]string(nil), cfg.Tools...)
	cfg.Skills = append([]CapabilityRef(nil), cfg.Skills...)
	cfg.Agents = append([]CapabilityRef(nil), cfg.Agents...)
	cfg.SkillPolicy.Requested = append([]string(nil), cfg.SkillPolicy.Requested...)
	cfg.AgentPolicy.Requested = append([]string(nil), cfg.AgentPolicy.Requested...)
	return cfg
}

// ValidateSessionName ensures the name cannot escape its parent directory via
// path traversal or absolute paths. Only valid filesystem names are allowed.
// It also rejects names that are not single-line or that contain control
// characters, so a model response that contains newlines, tabs, or other
// control bytes is never used as a filesystem path.
func ValidateSessionName(name string) error {
	if name == "" {
		return fmt.Errorf("session name is empty")
	}
	if filepath.IsAbs(name) {
		return fmt.Errorf("session name must not be an absolute path: %q", name)
	}
	if filepath.Clean(name) != name {
		return fmt.Errorf("session name must be clean: %q", name)
	}
	if containsDotDot(name) {
		return fmt.Errorf("session name must not contain path traversal: %q", name)
	}
	if containsSeparator(name) {
		return fmt.Errorf("session name must not contain path separators: %q", name)
	}
	if !isSingleLine(name) {
		return fmt.Errorf("session name must be a single line: %q", name)
	}
	if containsControlChar(name) {
		return fmt.Errorf("session name must not contain control characters: %q", name)
	}
	if len(name) > maxSessionNameLen {
		return fmt.Errorf("session name too long (%d > %d): %q", len(name), maxSessionNameLen, name)
	}
	return nil
}

// maxSessionNameLen is the maximum byte length of a session name. A filesystem
// component limit is 255 bytes on most systems, but we cap well below that to
// avoid overly long directory names and to keep the name safe for display.
const maxSessionNameLen = 200

// isSingleLine reports whether name contains no newline or carriage return.
func isSingleLine(name string) bool {
	for _, r := range name {
		if r == '\n' || r == '\r' {
			return false
		}
	}
	return true
}

// containsControlChar reports whether name contains any ASCII control character
// (code < 0x20 or 0x7f). Printable names are required.
func containsControlChar(name string) bool {
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] == 0x7f {
			return true
		}
	}
	return false
}

func containsDotDot(s string) bool {
	for i := 0; i <= len(s)-2; i++ {
		if s[i] == '.' && s[i+1] == '.' {
			return true
		}
	}
	return false
}

func containsSeparator(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '/' || s[i] == '\\' {
			return true
		}
	}
	return false
}

// RootSessionDir returns the filesystem directory for a root session by name.
// Layout: sessions/<name>/. An empty Sessions field falls back to
// <Root>/sessions so a partially-initialized Paths can never resolve session
// directories relative to the process working directory.
func RootSessionDir(p Paths, name string) string {
	base := p.Sessions
	if base == "" {
		base = filepath.Join(p.Root, "sessions")
	}
	return filepath.Join(base, name)
}

// ChildSessionOptions holds preallocated lineage for a delegated child session.
type ChildSessionOptions struct {
	ID               string
	ParentID         string
	RootID           string
	ParentToolCallID string
	Depth            int
	ParentSessionDir string
}

// ChildSessionDir returns the filesystem directory for a child session beneath
// its immediate parent. Layout: parentDir/agents/<childName>/
func ChildSessionDir(parentDir, childName string) string {
	return filepath.Join(parentDir, "agents", childName)
}

// SessionFilePath returns the chat document path for a resolved session directory.
// Layout: sessionDir/chat.json
func SessionFilePath(sessionDir string) string {
	return filepath.Join(sessionDir, "chat.json")
}

// SaveSessionDoc writes a session to sessionDir/chat.json.
func SaveSessionDoc(sessionDir string, doc SessionDoc, tally *TokenTally) error {
	if sessionDir == "" {
		return fmt.Errorf("session directory is required")
	}
	doc.Meta.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	doc.TokenTally = tally
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	path := SessionFilePath(sessionDir)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(sessionDir, ".chat-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0644); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err == nil {
		_ = os.Chtimes(sessionDir, info.ModTime(), info.ModTime())
	}
	return nil
}

// LoadSessionDoc reads a session from sessionDir/chat.json.
func LoadSessionDoc(sessionDir string) (SessionDoc, error) {
	// Protect even preliminary CLI/picker reads. The runtime takes its own
	// lease and verifies the source still exists before using this document.
	root := sessionDir
	for filepath.Base(filepath.Dir(root)) == "agents" {
		root = filepath.Dir(filepath.Dir(root))
	}
	lock, err := NewSessionLock(root)
	if err != nil {
		return SessionDoc{}, err
	}
	defer lock.Close()
	if err := lock.AcquireShared(); err != nil {
		return SessionDoc{}, err
	}

	if sessionDir == "" {
		return SessionDoc{}, fmt.Errorf("session directory is required")
	}
	file := SessionFilePath(sessionDir)
	data, err := os.ReadFile(file)
	if err != nil {
		return SessionDoc{}, err
	}
	var sf SessionDoc
	if err := json.Unmarshal(data, &sf); err != nil {
		return SessionDoc{}, err
	}
	return sf, nil
}

// LoadChildSession resolves a child session from its parent's tool-call link,
// loads the child document, and validates its identity against the parent and
// tool call. The child is resolved as parentDir/agents/ChildSessionName/chat.json.
//
// Validation checks:
//   - ChildSessionName is present in the tool-call execution.
//   - The child file exists and deserializes.
//   - Child Identity.ID matches the tool-call's ChildSessionID.
//   - Child Identity.ParentID matches the parent's Identity.ID.
//   - Child Identity.RootID matches the parent's Identity.RootID.
//   - Child Identity.ParentToolCallID matches the tool-call's ID.
//   - Child Identity.Depth equals parent's Depth + 1.
//
// Returns the loaded child document and its runtime directory on success.
func LoadChildSession(parentDir string, parent SessionDoc, toolCall ToolCallEntry) (doc SessionDoc, childDir string, err error) {
	childName := toolCall.Execution.ChildSessionName
	if childName == "" {
		return SessionDoc{}, "", fmt.Errorf("tool call %q has no child session name", toolCall.ID)
	}
	if err := ValidateSessionName(childName); err != nil {
		return SessionDoc{}, "", fmt.Errorf("tool call %q child session name: %w", toolCall.ID, err)
	}

	dir := ChildSessionDir(parentDir, childName)

	child, err := LoadSessionDoc(dir)
	if err != nil {
		return SessionDoc{}, "", fmt.Errorf("load child session at %s: %w", SessionFilePath(dir), err)
	}

	var validationErrors []string

	if toolCall.Execution.ChildSessionID != "" && child.Identity.ID != toolCall.Execution.ChildSessionID {
		validationErrors = append(validationErrors,
			fmt.Sprintf("child ID mismatch: tool call expects %q, child has %q",
				toolCall.Execution.ChildSessionID, child.Identity.ID))
	}

	if child.Identity.ParentID != parent.Identity.ID {
		validationErrors = append(validationErrors,
			fmt.Sprintf("child ParentID mismatch: expected parent ID %q, child has %q",
				parent.Identity.ID, child.Identity.ParentID))
	}

	if child.Identity.RootID != parent.Identity.RootID {
		validationErrors = append(validationErrors,
			fmt.Sprintf("child RootID mismatch: expected root ID %q, child has %q",
				parent.Identity.RootID, child.Identity.RootID))
	}

	if child.Identity.ParentToolCallID != toolCall.ID {
		validationErrors = append(validationErrors,
			fmt.Sprintf("child ParentToolCallID mismatch: expected tool call ID %q, child has %q",
				toolCall.ID, child.Identity.ParentToolCallID))
	}

	expectedDepth := parent.Identity.Depth + 1
	if child.Identity.Depth != expectedDepth {
		validationErrors = append(validationErrors,
			fmt.Sprintf("child Depth mismatch: expected %d (parent depth %d + 1), child has %d",
				expectedDepth, parent.Identity.Depth, child.Identity.Depth))
	}

	if len(validationErrors) > 0 {
		return SessionDoc{}, "", fmt.Errorf("child session identity validation failed: %s",
			validationErrors[0])
	}

	return child, dir, nil
}

// ListSessions returns available session info (name + chat document modified time), sorted by most recently modified.
func ListSessions(p Paths) []SessionInfo {
	entries, err := os.ReadDir(p.Sessions)
	if err != nil {
		return nil
	}

	var sessions []SessionInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := os.Stat(filepath.Join(p.Sessions, e.Name(), "chat.json"))
		if err != nil || info.IsDir() {
			continue
		}
		sessions = append(sessions, SessionInfo{
			Name:    e.Name(),
			ModTime: info.ModTime(),
		})
	}

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].ModTime.After(sessions[j].ModTime)
	})

	return sessions
}

// RemoveNonPersistentSessions deletes session directories whose chat.json has
// config.persist set to false. These are sessions created with --no-save,
// which are intended to be transient and cleaned up on the next startup.
//
// Each candidate directory is protected by an exclusive cross-process lock
// (session directory / .squid-os.lock) before deletion. A session whose lock
// is held by another process (typically one still running) is skipped and
// left intact. Sessions that cannot be read, are malformed, or are ambiguous
// (e.g. missing chat.json or persist field missing in the JSON) are also
// preserved to avoid mass-deleting real sessions.
//
// activeSessionDir, if non-empty, is the session currently being loaded and
// must not be deleted. Returns the list of removed session names.
func RemoveNonPersistentSessions(p Paths, activeSessionDir string) ([]string, error) {
	return removeNonPersistentSessions(p, activeSessionDir, NewSessionLock)
}

// Pass the lock opener explicitly so tests can change persistence at the
// pre-lock boundary without global hooks or timing-dependent races.
func removeNonPersistentSessions(p Paths, activeSessionDir string, openLock func(string) (*SessionLock, error)) ([]string, error) {
	entries, err := os.ReadDir(p.Sessions)
	if err != nil {
		return nil, err
	}

	var removed []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(p.Sessions, e.Name())
		if dir == activeSessionDir {
			continue
		}
		if !isNonPersistentSession(dir) {
			continue
		}
		// Try to acquire the session lock before deleting. If another
		// process holds it, the session is active and must not be deleted.
		lock, err := openLock(dir)
		if err != nil {
			// Can't even open the lock file — skip (conservative).
			continue
		}
		if err := lock.Acquire(); err != nil {
			// Another process holds the lock — session is live.
			_ = lock.Close()
			continue
		}
		// The pre-lock classification may be stale after a concurrent save.
		if !isNonPersistentSession(dir) {
			_ = lock.Close()
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			_ = lock.Close()
			return removed, fmt.Errorf("remove session %s: %w", e.Name(), err)
		}
		_ = lock.Close()
		removed = append(removed, e.Name())
	}

	return removed, nil
}

// isNonPersistentSession returns true only when the session is clearly
// non-persistent (persist is explicitly false in chat.json) AND the chat.json
// file exists and is well-formed. This conservative check avoids deleting
// sessions whose persist field is missing or whose document is unreadable.
//
// With the new encoding (no omitempty), a transient session created by the
// runtime will have `"persist": false` in its JSON. A persistent session will
// have `"persist": true`. Legacy sessions that were written before this
// encoding change will be missing the key entirely; they are preserved.
func isNonPersistentSession(dir string) bool {
	// Read the raw JSON to check for the "persist" key explicitly.
	data, err := os.ReadFile(SessionFilePath(dir))
	if err != nil {
		return false
	}
	raw, ok := cleanupJSONObject(data)
	if !ok {
		return false
	}
	cfg, ok := cleanupJSONObject(raw["config"])
	return ok && bytes.Equal(bytes.TrimSpace(cfg["persist"]), []byte("false"))
}

// cleanupJSONObject rejects non-objects and duplicate keys instead of allowing
// encoding/json's last-key-wins behavior to classify ambiguous documents.
func cleanupJSONObject(data []byte) (map[string]json.RawMessage, bool) {
	if !json.Valid(data) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		key, ok := token.(string)
		if !ok {
			return nil, false
		}
		if _, exists := fields[key]; exists {
			return nil, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		fields[key] = value
	}
	return fields, true
}
