package chat

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	goai_provider "github.com/zendev-sh/goai/provider"

	"squid-os/internal/chat/provider"
	"squid-os/internal/config"
	"squid-os/internal/environment"
	"squid-os/internal/media"
	runtimeconfig "squid-os/internal/runtime"
	"squid-os/internal/tools"
)

// Session is the pure runtime session: persisted document + pure stream state.
type Session struct {
	Doc     config.SessionDoc
	Stream  StreamState
	Info    config.SessionInfo
	Paths   config.Paths
	Catalog runtimeconfig.Catalog
	// SessionDir is the canonical or provisional directory that would contain
	// chat.json. It is always set, even before the session has been persisted.
	SessionDir string
	// Workspace manages session-local media files. May be nil for sessions
	// that haven't initialized attachment support yet.
	Workspace media.Workspace
	// capsCache / capsCacheKey cache ModelCapabilities per (provider, model).
	capsCache    goai_provider.ModelCapabilities
	capsCacheKey string
	// turnCtx bounds in-flight tool child processes for the active turn.
	// Cancelled by user interrupt (ctrl+c) so running children are killed;
	// reset at the start of each stream. Nil means "no active bound" and
	// tools fall back to their own timeouts.
	turnCtx    context.Context
	turnCancel context.CancelFunc
	// Runtime lease is independent of any parent's descriptor.
	use              *config.TreeUse
	AutoNameEligible bool
	// onUserMessage is called when a user message is appended (for naming).
	onUserMessage func(*Session)
	// docCommitted marks that this in-memory root has written its first
	// chat.json. A second in-memory root with the same directory must fail
	// rather than overwrite it (first writer wins). Set under lifetimeMu.
	docCommitted bool
	lock         *config.SessionLock
	closed       bool
	lifetimeMu   sync.Mutex
}

// NewRootSession creates a root session with a canonical directory.
func NewRootSession(cfg config.SessionConfig, paths config.Paths, catalog runtimeconfig.Catalog) *Session {
	name := sessionName(cfg.Name)
	id := uuid.New().String()
	s := newSessionWithIdentity(cfg, config.SessionIdentity{ID: id, RootID: id}, config.RootSessionDir(paths, name), paths, catalog)
	s.AutoNameEligible = cfg.AutoNameEligible
	return s
}

// NewChildSession creates a child session beneath its immediate parent.
func NewChildSession(cfg config.SessionConfig, identity config.SessionIdentity, parentSessionDir string, paths config.Paths, catalog runtimeconfig.Catalog) *Session {
	name := sessionName(cfg.Name)
	return newSessionWithIdentity(cfg, identity, config.ChildSessionDir(parentSessionDir, name), paths, catalog)
}

func newSessionWithIdentity(cfg config.SessionConfig, identity config.SessionIdentity, sessionDir string, paths config.Paths, catalog runtimeconfig.Catalog) *Session {
	name := filepath.Base(sessionDir)
	if cfg.Name == "" {
		cfg.Name = name
	}
	doc := config.NewSessionDocWithIdentity(cfg, identity)
	s := &Session{Doc: doc, Paths: paths, Catalog: catalog, SessionDir: sessionDir}
	return initSessionMessages(s, cfg)
}

// Start is a no-op kept for call-site compatibility. Session construction and
// start are purely in-memory: no directory, lock file, or marker is created
// until the first Save. This guarantees that a session which never saves
// (e.g. a test that fails at setup) leaves zero artifacts on disk.
func (s *Session) Start() error { return nil }

// ensureTree materializes the session's root directory and lifetime lease on
// first use (the first Save or SaveAs). It is idempotent and creates nothing
// for sessions that stay in memory.
func (s *Session) ensureTree() error {
	s.lifetimeMu.Lock()
	defer s.lifetimeMu.Unlock()
	return s.ensureTreeUnlocked()
}

// ensureTreeUnlocked does the tree materialization; callers hold lifetimeMu.
func (s *Session) ensureTreeUnlocked() error {
	if s.closed {
		return fmt.Errorf("session is closed")
	}
	if s.lock != nil {
		return nil
	}
	rootDir := s.rootDir()
	if rootDir == "" {
		return fmt.Errorf("session requires root directory")
	}
	// Only new roots may create their root. Children must never resurrect a
	// deleted parent tree. Empty new directories are conservatively preserved.
	if s.Doc.Identity.Depth == 0 {
		if err := os.MkdirAll(filepath.Dir(rootDir), 0755); err != nil {
			return err
		}
		// The directory may already exist (e.g. re-opening a session by name
		// in the same process). os.Mkdir fails on an existing directory, so
		// verify it is a real directory and only then acquire the lease.
		if err := os.Mkdir(rootDir, 0755); err != nil {
			if !os.IsExist(err) {
				return err
			}
			var info os.FileInfo
			if info, err = os.Lstat(rootDir); err != nil {
				return err
			} else if !info.IsDir() {
				return fmt.Errorf("session path %s is not a directory", rootDir)
			}
		}
	}
	lock, err := config.NewSessionLock(rootDir)
	if err != nil {
		return err
	}
	if err := lock.AcquireShared(); err != nil {
		_ = lock.Close()
		return err
	}
	use, err := config.OpenTreeUse(s.rootDir())
	if err != nil {
		lock.Close()
		return err
	}
	s.use = use
	s.lock = lock
	return nil
}

// retainWorker protects disk-backed asynchronous work after its UI owner exits.
// Pure in-memory sessions used by core callers have no lease to retain.
func (s *Session) retainWorker() (func(), error) {
	s.lifetimeMu.Lock()
	defer s.lifetimeMu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("session is closed")
	}
	if s.lock == nil {
		return func() {}, nil
	}
	lock, err := config.NewSessionLock(s.rootDir())
	if err != nil {
		return nil, err
	}
	if err := lock.AcquireShared(); err != nil {
		_ = lock.Close()
		return nil, err
	}
	use, err := config.OpenTreeUse(s.rootDir())
	if err != nil {
		lock.Close()
		return nil, err
	}
	return func() { use.Close(); _ = lock.Close() }, nil
}

// rootDir returns the directory whose tree this session's lock protects. For a
// root session it is SessionDir itself; for a child session it is the root
// directory, which is the parent session's directory (the child lives under
// parentDir/agents/<child>/). The child's own directory is not the protection
// unit — the whole root tree is.
func (s *Session) rootDir() string {
	if s.Doc.Identity.Depth == 0 {
		return s.SessionDir
	}
	// A child lives at <parentDir>/agents/<childName>/, so the root (at depth 0)
	// is the parent's directory. The immediate parent dir is the child's
	// SessionDir's grandparent. For depth 1 the root is the parent dir.
	// For deeper children we walk up: each child level adds /agents/<name>.
	// We derive the root by climbing until we are at a path that is not under
	// an "agents" directory of its parent.
	dir := s.SessionDir
	for i := 0; i < s.Doc.Identity.Depth; i++ {
		// The child dir is <parentDir>/agents/<childName>. Its parent is
		// <parentDir>/agents; the parent dir (one level up from agents) is
		// the parent session's dir.
		// But for a depth-1 child the root is the immediate parent session dir.
		// Simplest: walk up Depth levels, each level removing /agents/<name>.
		parent := filepath.Dir(dir)   // .../agents
		parent = filepath.Dir(parent) // .../parent session dir (or root)
		dir = parent
	}
	return dir
}

// Close releases the session's lifecycle lock. Safe to call multiple times and
// when the lock is nil (not acquired). The lock file is left in place.
func (s *Session) Close() {
	s.lifetimeMu.Lock()
	defer s.lifetimeMu.Unlock()
	s.closed = true
	if s.use != nil {
		s.use.Close()
		s.use = nil
	}
	if s.lock != nil {
		_ = s.lock.Close()
		s.lock = nil
	}
}

func sessionName(name string) string {
	if name != "" {
		return name
	}
	return time.Now().Format("2006-01-02_15-04-05")
}

func initSessionMessages(s *Session, cfg config.SessionConfig) *Session {
	paths := s.Paths
	catalog := s.Catalog

	sysContent := config.LoadSystemPrompt(paths, cfg.SystemPromptFile)
	s.Append(config.Message{
		ID:          "sys0",
		Role:        config.RoleSystem,
		Text:        sysContent,
		Label:       "System Prompt",
		Params:      map[string]string{"file": cfg.SystemPromptFile},
		InputTokens: CountTokensApproxString(sysContent),
	})

	env := environment.LoadEnvironment(paths, cfg, catalog)
	envContent := environment.FormatEnvironment(env)
	envSections := environment.ExtractSectionNames(envContent)
	s.Append(config.Message{
		ID:          "env0",
		Role:        config.RoleSystem,
		Text:        envContent,
		Label:       "Environment",
		Params:      map[string]string{"sections": strings.Join(envSections, ", ")},
		InputTokens: CountTokensApproxString(envContent),
	})

	if cfg.AgentSystem != "" {
		agentText := "## Agent [" + cfg.AgentName + "]\n\n" + cfg.AgentSystem
		s.Append(config.Message{
			ID:          "agent0",
			Role:        config.RoleSystem,
			Text:        agentText,
			Label:       "Agent System",
			Params:      map[string]string{"name": cfg.AgentName},
			InputTokens: CountTokensApproxString(agentText),
		})
	}

	s.Append(BuildConfigMsg(cfg.Inference, cfg.Target))
	if toolsMsg := BuildToolsEnabledMsg(s.GetTools()); toolsMsg.ID != "" {
		s.Append(toolsMsg)
	}

	s.RefreshTokenTally()
	return s
}

// LoadSession wraps a persisted session at its canonical source directory.
// For roots whose configured name differs from the directory name, the session
// tree is renamed to match the name. Children always remain at their supplied
// nested directory.
func LoadSession(sd config.SessionDoc, sessionDir string, paths config.Paths, catalog runtimeconfig.Catalog) (*Session, error) {
	currentName := filepath.Base(sessionDir)
	isRoot := sd.Identity.Depth == 0 && sd.Identity.ParentID == ""
	if !isRoot && sd.Config.Name != "" && sd.Config.Name != currentName {
		return nil, fmt.Errorf("child session save-as is not supported: current=%q requested=%q", currentName, sd.Config.Name)
	}

	// Acquire without creating the source: a removed source must not be revived.
	s := &Session{Doc: sd, Paths: paths, Catalog: catalog, SessionDir: sessionDir}
	lock, err := config.NewSessionLock(s.rootDir())
	if err != nil {
		return nil, err
	}
	if err := lock.AcquireShared(); err != nil {
		_ = lock.Close()
		return nil, err
	}
	use, err := config.OpenTreeUse(s.rootDir())
	if err != nil {
		lock.Close()
		return nil, err
	}
	s.use = use
	s.lock = lock
	success := false
	defer func() {
		if !success {
			s.Close()
		}
	}()
	current, err := config.LoadSessionDoc(sessionDir)
	if err != nil {
		return nil, err
	}
	if current.Identity.ID != sd.Identity.ID || current.Identity.RootID != sd.Identity.RootID {
		return nil, fmt.Errorf("session source changed during load")
	}

	if isRoot && sd.Config.Name != "" && sd.Config.Name != currentName {
		requested := sd.Config.Name
		s.Doc.Config.Name = currentName
		if err := s.SaveAs(requested, false); err != nil {
			return nil, err
		}
		sessionDir = s.SessionDir
	}

	info := config.SessionInfo{Name: filepath.Base(sessionDir)}
	if sd.Meta.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, sd.Meta.UpdatedAt); err == nil {
			info.ModTime = t
		}
	}
	s.Info = info
	s.SessionDir = sessionDir
	s.InitWorkspace()
	// Hold the cross-process lifecycle lock for the session's root tree so
	// startup cleanup cannot delete this live session while it runs.

	if msgIdx, repaired := s.repairInterruptedTools(); repaired {
		FlushToolMessage(s, msgIdx)
		if err := s.Save(); err != nil {
			return nil, fmt.Errorf("persist interrupted tool recovery: %w", err)
		}
	}
	// Propagate the resolved auto-name eligibility onto the session. For
	// sessions loaded via the interactive UI (loadUISession), the runtime
	// Resolve step sets AutoNameEligible based on the session name; for
	// sessions loaded directly from disk it is false (not persisted).
	s.AutoNameEligible = s.Doc.Config.AutoNameEligible
	s.RefreshTokenTally()
	success = true
	return s, nil
}

// LoadRootSession resolves the source root name before delegating to the generic
// loader. LoadSession may rename the root when its configured name differs.
func LoadRootSession(sd config.SessionDoc, sourceName string, paths config.Paths, catalog runtimeconfig.Catalog) (*Session, error) {
	return LoadSession(sd, config.RootSessionDir(paths, sourceName), paths, catalog)
}

func (s *Session) repairInterruptedTools() (int, bool) {
	for msgIdx := range s.Doc.Messages {
		entries := s.Doc.Messages[msgIdx].ToolCalls
		firstRunning := -1
		for i := range entries {
			if entries[i].Execution.Status == tools.ResultStatusRunning {
				firstRunning = i
				break
			}
		}
		if firstRunning < 0 {
			continue
		}

		entries[firstRunning].Execution.Status = tools.ResultStatusError
		entries[firstRunning].Execution.Result = ""
		entries[firstRunning].Execution.Error = "interrupted during execution"
		for i := firstRunning + 1; i < len(entries); i++ {
			switch entries[i].Execution.Status {
			case "", tools.ResultStatusPending, tools.ResultStatusRunning:
				entries[i].Execution.Status = tools.ResultStatusError
				entries[i].Execution.Result = ""
				entries[i].Execution.Error = "not executed due to runtime interruption"
			}
		}
		s.Doc.Messages[msgIdx].ToolCalls = entries
		return msgIdx, true
	}
	return -1, false
}

// Save persists the session in its canonical directory and ensures the
// cross-process lifecycle lock is held for the session's root tree (so startup
// cleanup cannot delete this live session). The lock is acquired lazily on the
// first save creates the root and takes its lease before writing chat.json.
//
// A brand-new in-memory root whose target document already exists belongs to
// another session and must fail rather than overwrite it (first writer wins).
// Re-saving a document that was loaded from disk — or one this process already
// committed — always succeeds: the identity check below accepts only the same
// document, so a foreign doc in the same directory is still rejected.
func (s *Session) Save() error {
	s.lifetimeMu.Lock()
	defer s.lifetimeMu.Unlock()
	if err := s.ensureTreeUnlocked(); err != nil {
		return err
	}
	s.RefreshTokenTally()
	if s.Doc.Identity.Depth == 0 && !s.docCommitted {
		path := config.SessionFilePath(s.SessionDir)
		if _, err := os.Lstat(path); err == nil {
			current, loadErr := config.LoadSessionDoc(s.SessionDir)
			if loadErr == nil &&
				current.Identity.ID == s.Doc.Identity.ID &&
				current.Identity.RootID == s.Doc.Identity.RootID {
				// Same document persisted earlier (crash recovery, re-open):
				// adopt it instead of refusing to save.
			} else {
				return fmt.Errorf("session %s already exists", s.SessionDir)
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat session document %s: %w", s.SessionDir, err)
		}
		s.docCommitted = true
	}
	return config.SaveSessionDoc(s.SessionDir, s.Doc, s.Doc.TokenTally)
}

// SaveAs is the root-only save/rename boundary. Independent tree users
// (other roots, children and asynchronous workers) cause a busy error.
func (s *Session) SaveAs(name string, promote bool) error {
	if s.Doc.Identity.Depth != 0 || s.Doc.Identity.ParentID != "" {
		return fmt.Errorf("cannot rename child sessions")
	}
	if err := config.ValidateSessionName(name); err != nil {
		return err
	}
	s.lifetimeMu.Lock()
	defer s.lifetimeMu.Unlock()
	if err := s.ensureTreeUnlocked(); err != nil {
		return err
	}
	release, err := s.use.Exclusive()
	if err != nil {
		return err
	}
	defer release()
	s.docCommitted = true
	oldDir := s.SessionDir
	oldName := filepath.Base(oldDir)
	doc := s.Doc
	doc.Config.Name = name
	if promote {
		doc.Config.Persist = true
	}
	// A rename into a brand-new directory must never overwrite an existing
	// tree: the renameat2 NOREPLACE move is the authoritative check, but the
	// document commit must not create or clobber a destination that
	// appeared after the move.
	commitCreate := false
	if name != oldName && !s.docCommitted {
		if _, statErr := os.Lstat(config.SessionFilePath(config.RootSessionDir(s.Paths, name))); statErr != nil {
			commitCreate = true
		}
	}
	// Stage the complete document before moving any user data.
	stage, err := os.MkdirTemp(s.Paths.Sessions, ".rename-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := config.SaveSessionDoc(stage, doc, doc.TokenTally); err != nil {
		return err
	}
	newDir, err := config.RenameSessionTree(s.Paths, oldName, name)
	if err != nil {
		return err
	}
	if err := s.commitStagedDoc(config.SessionFilePath(stage), config.SessionFilePath(newDir), commitCreate); err != nil {
		if newDir != oldDir {
			if _, rollbackErr := config.RenameSessionTree(s.Paths, name, oldName); rollbackErr != nil {
				// Keep runtime paths usable even if an external destination blocks rollback.
				s.SessionDir = newDir
				s.Doc.Config.Name = name
				s.lock.Rebind(newDir)
				s.InitWorkspace()
				recovery := filepath.Join(newDir, "rename-recovery.json")
				_ = os.Rename(config.SessionFilePath(stage), recovery)
				return fmt.Errorf("document commit: %v; rollback: %v; tree retained at %s, staged document at %s", err, rollbackErr, newDir, recovery)
			}
		}
		return err
	}
	s.Doc = doc
	s.SessionDir = newDir
	s.docCommitted = true
	s.lock.Rebind(newDir)
	s.InitWorkspace()
	s.Info.Name = name
	s.Info.ModTime = time.Now()
	s.AutoNameEligible = false
	return nil
}

// commitStagedDoc moves the staged document into the target session
// directory. When createOnly is true the destination chat.json must not
// exist (an exclusive new-root creation); an existing file is an error, not
// an overwrite.
func (s *Session) commitStagedDoc(src, dst string, createOnly bool) error {
	if createOnly {
		if _, err := os.Lstat(dst); err == nil {
			return fmt.Errorf("destination session document %s already exists", dst)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat destination %s: %w", dst, err)
		}
	}
	return os.Rename(src, dst)
}

// Append appends a message to the session. If msg is a user message and a
// naming callback is set, it fires the naming hook *after* the message has
// been appended so the coordinator can see it in the history.
func (s *Session) Append(msg config.Message) {
	if msg.Role == config.RoleUser {
		msg.Text = s.resolveFileReferences(msg.Text)
		msg.Attachments = s.resolveAttachmentRefs(msg.Text)
	}
	s.Doc.Messages = append(s.Doc.Messages, msg)
	s.RefreshTokenTally()
	if msg.Role == config.RoleUser && s.onUserMessage != nil {
		s.onUserMessage(s)
	}
}

// SetUserMessageCallback sets the callback to fire when a user message is appended.
// The session is passed to the callback so it can use the exact session that fired it.
// Used for naming coordination. Pass nil to disable.
func (s *Session) SetUserMessageCallback(fn func(*Session)) {
	s.onUserMessage = fn
}

// resolveAttachmentRefs returns an AttachmentRef for each attachment whose
// canonical reference appears in the message text. This is stored on the
// message at creation time so BuildContext doesn't re-scan the text.
func (s *Session) resolveAttachmentRefs(text string) []config.AttachmentRef {
	var refs []config.AttachmentRef
	for _, a := range s.Doc.Attachments {
		if strings.Contains(text, a.CanonicalRef()) {
			refs = append(refs, config.AttachmentRef{
				File:   a.FileName,
				Tokens: EstimateAttachmentTokens(a),
			})
		}
	}
	return refs
}

func (s *Session) TruncateTo(n int) {
	if n < 0 {
		n = 0
	}
	if n >= len(s.Doc.Messages) {
		return
	}
	s.Doc.Messages = s.Doc.Messages[:n]
	s.RefreshTokenTally()
}

func (s *Session) TruncateToUser() (userText string) {
	n := len(s.Doc.Messages)
	for i := n - 1; i >= 0; i-- {
		if s.Doc.Messages[i].Role == config.RoleUser {
			userText = s.Doc.Messages[i].Text
			s.TruncateTo(i)
			return userText
		}
	}
	return ""
}

func (s *Session) CancelTruncate() (userText string, truncated bool) {
	n := len(s.Doc.Messages)
	if n == 0 {
		return "", false
	}
	for i := n - 1; i >= 0; i-- {
		if s.Doc.Messages[i].Role == config.RoleUser {
			userText = s.Doc.Messages[i].Text
			break
		}
	}
	if n > 0 && s.Doc.Messages[n-1].Role == config.RoleUser {
		s.TruncateTo(n - 1)
		truncated = true
	}
	return userText, truncated
}

func (s *Session) HasUserMessage() bool {
	for _, msg := range s.Doc.Messages {
		if msg.Role == config.RoleUser {
			return true
		}
	}
	return false
}

func (s *Session) Messages() []config.Message { return s.Doc.Messages }

func (s *Session) BuildMessages() []goai_provider.Message { return BuildAPIMessages(s.Doc.Messages) }

// BuildContext returns the next provider-message snapshot and refreshes its context tally.
func (s *Session) BuildContext() Context {
	caps := s.ModelCaps()
	ctx := BuildContext(s.Doc.Messages, s.Doc.Config.ContextCompaction, s.mediaBaseDir(), s.Doc.Attachments, &caps)

	if s.Doc.TokenTally == nil {
		s.Doc.TokenTally = &config.TokenTally{}
	}
	s.Doc.TokenTally.Context = ctx.TokenTally()

	return ctx
}

// ToolContext builds the runtime context passed to a tool's Execute/Preview.
func (s *Session) ToolContext(toolCallID string, childRef tools.ChildSessionRef) tools.RuntimeContext {
	s.EnsureWorkspace()
	var ingestSvc *media.IngestService
	if s.Workspace != nil {
		ingestSvc = media.NewIngestService(s.Workspace, media.DefaultLimits,
			func() []media.Attachment { return s.Doc.Attachments },
			func(a media.Attachment) { s.AddAttachment(a) },
		)
	}
	return tools.RuntimeContext{
		Config:        s.Doc.Config,
		Catalog:       s.Catalog,
		Identity:      s.Doc.Identity,
		SessionDir:    s.SessionDir,
		ToolCallID:    toolCallID,
		ChildRef:      childRef,
		IngestService: ingestSvc,
		TurnCtx:       s.turnCtx,
	}
}

// BeginTurnCtx starts a fresh turn context for the active turn. Called at
// stream start so every tool child spawned this turn shares one cancellation
// boundary. Any previous context is cancelled and replaced. The new context
// derives from parent (the runner's context) when non-nil, so an external
// deadline (headless --max-time) also kills in-flight tool children; pass
// nil for standalone/TUI use where ctrl+c is the only cancellation source.
func (s *Session) BeginTurnCtx(parent context.Context) {
	s.CancelTurnCtx()
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	s.turnCtx = ctx
	s.turnCancel = cancel
}

// CancelTurnCtx cancels the active turn's context, killing in-flight tool
// child processes (via their derived contexts / process groups). Safe to call
// when no context is active. Note: turnCtx is intentionally NOT niled —
// contexts derived from it (tool children, worker loop) must observe the
// cancellation; BeginTurnCtx replaces it for the next turn.
func (s *Session) CancelTurnCtx() {
	if s.turnCancel != nil {
		s.turnCancel()
		s.turnCancel = nil
	}
}

// TurnContext returns the live turn context, or nil when no turn is active.
// Callers derive their own contexts from it so a single CancelTurnCtx
// propagates to every bound goroutine and child process.
func (s *Session) TurnContext() context.Context {
	return s.turnCtx
}

func (s *Session) GetTools() []tools.Tool {
	allowed := make(map[string]bool, len(s.Doc.Config.Tools))
	for _, name := range s.Doc.Config.Tools {
		allowed[name] = true
	}
	registered := tools.GetTools()
	out := make([]tools.Tool, 0, len(s.Doc.Config.Tools))
	for _, tool := range registered {
		if allowed[tool.Name] {
			out = append(out, tool)
		}
	}
	return out
}

func (s *Session) GetTool(name string) *tools.Tool {
	for _, allowed := range s.Doc.Config.Tools {
		if allowed == name {
			return tools.GetRegistry().Get(name)
		}
	}
	return nil
}

func (s *Session) SetTools(names []string) {
	s.Doc.Config.Tools = append([]string(nil), names...)
}

func (s *Session) GetSkills() []config.CapabilityRef {
	return append([]config.CapabilityRef(nil), s.Doc.Config.Skills...)
}

func (s *Session) SetSkills(refs []config.CapabilityRef) {
	s.Doc.Config.Skills = append([]config.CapabilityRef(nil), refs...)
}

func (s *Session) GetAgents() []config.CapabilityRef {
	return append([]config.CapabilityRef(nil), s.Doc.Config.Agents...)
}

func (s *Session) SetAgents(refs []config.CapabilityRef) {
	s.Doc.Config.Agents = append([]config.CapabilityRef(nil), refs...)
}

// ReloadCatalog atomically swaps workspace catalog and effective capability state.
func (s *Session) ReloadCatalog(path string) (string, error) {
	catalog, err := runtimeconfig.LoadCatalog(s.Paths, path)
	if err != nil {
		return "", err
	}
	resolved := catalog.Resolve(s.Doc.Config.SkillPolicy, s.Doc.Config.AgentPolicy)

	active := s.Doc.Config.ActiveSkill
	oldActive, oldOK := findCapabilityRef(s.Doc.Config.Skills, active)
	newActive, newOK := findCapabilityRef(resolved.Skills, active)

	s.Catalog = catalog
	s.Doc.Config.WorkingDir = path
	s.SetSkills(resolved.Skills)
	s.SetAgents(resolved.Agents)
	if active != "" && (!oldOK || !newOK || oldActive != newActive) {
		s.Doc.Config.ActiveSkill = ""
	}
	return formatWorkspaceState(s.Paths, path, catalog.FormatCapabilities(s.Doc.Config)), nil
}

func formatWorkspaceState(paths config.Paths, workingDir, capabilities string) string {
	info := environment.LoadProjectInfo(workingDir, paths.ProjectDir)
	var b strings.Builder
	b.WriteString("## [Project]\n")
	b.WriteString(environment.FormatProjectInfo(info))
	workspaceRoot := filepath.Join(workingDir, ".squid-os")
	b.WriteString("- workspace-memory: " + filepath.Join(workspaceRoot, "memory") + "\n")
	b.WriteString("- workspace-skills: " + filepath.Join(workspaceRoot, "skills") + "\n")
	b.WriteString("- workspace-agents: " + filepath.Join(workspaceRoot, "agents") + "\n\n")
	b.WriteString(capabilities)
	return b.String()
}

func findCapabilityRef(refs []config.CapabilityRef, name string) (config.CapabilityRef, bool) {
	for _, ref := range refs {
		if ref.Name == name {
			return ref, true
		}
	}
	return config.CapabilityRef{}, false
}

func (s *Session) CurrentSkill() string { return s.Doc.Config.ActiveSkill }

func (s *Session) CurrentTarget() string { return s.Doc.Config.Target }

func (s *Session) EffectiveSkill() string {
	if s.Doc.Pending != nil && s.Doc.Pending.ActiveSkill != nil {
		return *s.Doc.Pending.ActiveSkill
	}
	return s.Doc.Config.ActiveSkill
}

func (s *Session) SetCurrentSkill(name string) {
	s.Doc.Config.ActiveSkill = name
	if s.Doc.Pending != nil {
		s.Doc.Pending.ActiveSkill = nil
	}
}

func (s *Session) PendingSkill() *string {
	if s.Doc.Pending != nil {
		return s.Doc.Pending.ActiveSkill
	}
	return nil
}

func (s *Session) SetPendingSkill(name string) {
	if s.Doc.Pending == nil {
		s.Doc.Pending = &config.PendingConfig{}
	}
	s.Doc.Pending.ActiveSkill = &name
}

func (s *Session) CurrentInference() config.InferenceConfig { return s.Doc.Config.Inference }

func (s *Session) EffectiveInference() config.InferenceConfig {
	if s.Doc.Pending != nil && s.Doc.Pending.Inference != nil {
		return *s.Doc.Pending.Inference
	}
	return s.Doc.Config.Inference
}

func (s *Session) DesiredInference(fallback config.InferenceConfig) config.InferenceConfig {
	if s.Doc.Pending != nil && s.Doc.Pending.Inference != nil {
		return *s.Doc.Pending.Inference
	}
	return fallback
}

func (s *Session) SetPendingInference(cfg config.InferenceConfig) {
	if cfg == s.Doc.Config.Inference {
		if s.Doc.Pending != nil {
			s.Doc.Pending.Inference = nil
		}
		return
	}

	// Before the first user turn, inference changes redefine the session's
	// bootstrap configuration rather than creating a transition message.
	if !s.HasUserMessage() && s.PushConfigChange(cfg) {
		if s.Doc.Pending != nil {
			s.Doc.Pending.Inference = nil
		}
		return
	}

	if s.Doc.Pending == nil {
		s.Doc.Pending = &config.PendingConfig{}
	}
	s.Doc.Pending.Inference = &cfg
}

func (s *Session) SetInference(cfg config.InferenceConfig) {
	s.Doc.Config.Inference = cfg
	if s.Doc.Pending != nil {
		s.Doc.Pending.Inference = nil
	}
	s.InvalidateCaps()
}

func (s *Session) PushConfigChange(cfg config.InferenceConfig) bool {
	if s.HasUserMessage() {
		return false
	}

	for i := range s.Doc.Messages {
		if s.Doc.Messages[i].ID == "config0" {
			s.Doc.Messages[i] = BuildConfigMsg(cfg, s.Doc.Config.Target)
			s.Doc.Initial.Inference = cfg
			s.Doc.Config.Inference = cfg
			s.RefreshTokenTally()
			return true
		}
	}

	return false
}

func (s *Session) PushSystemPromptChange(oldFile, newFile string, paths config.Paths) {
	for i := range s.Doc.Messages {
		if s.Doc.Messages[i].ID == "sys0" {
			newContent := config.LoadSystemPrompt(paths, newFile)
			s.Doc.Messages[i].Text = newContent
			s.Doc.Messages[i].Label = "System Prompt"
			s.Doc.Messages[i].Params = map[string]string{"file": newFile}
			s.Doc.Messages[i].InputTokens = CountTokensApproxString(newContent)
			s.Append(config.Message{
				ID:     fmt.Sprintf("msg_%d", len(s.Doc.Messages)+1),
				Role:   config.RoleInternal,
				Text:   fmt.Sprintf("Switched system prompt from %s to %s", oldFile, newFile),
				Label:  "System Prompt Changed",
				Params: map[string]string{"from": oldFile, "to": newFile},
			})
			return
		}
	}
}

func (s *Session) PushThinkingSwitch(thinking config.ThinkingConfig) {
	to := "off"
	if thinking.Enabled {
		to = "on"
	}
	s.Append(config.Message{
		ID:     fmt.Sprintf("msg_%d", len(s.Doc.Messages)+1),
		Role:   config.RoleInternal,
		Text:   fmt.Sprintf("Switched thinking %s", to),
		Label:  "Thinking Switched",
		Params: map[string]string{"to": to},
	})
}

func (s *Session) PushModelSwitch(oldModel, newModel string) {
	s.Append(config.Message{
		ID:     fmt.Sprintf("msg_%d", len(s.Doc.Messages)+1),
		Role:   config.RoleInternal,
		Text:   fmt.Sprintf("Switched model from %s to %s", oldModel, newModel),
		Label:  "Model Switched",
		Params: map[string]string{"from": oldModel, "to": newModel},
	})
	s.InvalidateCaps()
}

func BuildConfigMsg(inf config.InferenceConfig, target string) config.Message {
	thinkStr := "off"
	if inf.Thinking.Enabled {
		thinkStr = "on"
	}
	params := map[string]string{"provider": inf.Provider, "model": inf.Model, "thinking": thinkStr}
	if target != "" {
		params["session-mode"] = target
	}
	return config.Message{
		ID:     "config0",
		Role:   config.RoleInternal,
		Label:  "Init Config",
		Params: params,
	}
}

func BuildToolsEnabledMsg(tl []tools.Tool) config.Message {
	if len(tl) == 0 {
		return config.Message{}
	}
	var names []string
	var textLines []string
	for _, t := range tl {
		names = append(names, t.Name)
		textLines = append(textLines, fmt.Sprintf("- %s: %s", t.Name, t.Description))
	}
	rawJSON, _ := MarshalToolsJSON(tl)
	return config.Message{
		ID:          "tools0",
		Role:        config.RoleInternal,
		Text:        strings.Join(textLines, "\n"),
		Label:       "Tools Enabled",
		Params:      map[string]string{"tools": strings.Join(names, ", ")},
		InputTokens: CountTokensApproxString(string(rawJSON)),
	}
}

func CountTokensApproxString(s string) int {
	n := len(s) / 4
	if n == 0 && len(s) > 0 {
		n = 1
	}
	return n
}

func NewUserMessage(id, text string) config.Message {
	return config.Message{
		ID:          id,
		Role:        config.RoleUser,
		CreatedAt:   time.Now(),
		Text:        text,
		InputTokens: CountTokensApproxString(text),
	}
}

// --- Attachment Methods ---

// InitWorkspace initializes the session's media workspace.
// Always uses a persistent workspace backed by the session directory.
// Safe to call multiple times — it rebinds the workspace if the session
// directory has changed.
func (s *Session) InitWorkspace() {
	// Ensure Attachments slice is initialized so the workspace and session
	// share the same underlying array. Appending to s.Doc.Attachments will
	// be visible through the workspace's Registry.
	if s.Doc.Attachments == nil {
		s.Doc.Attachments = make([]media.Attachment, 0)
	}

	if s.Workspace != nil {
		if ws, ok := s.Workspace.(*media.PersistentWorkspace); ok {
			if ws.Dir() == media.NewPersistentWorkspace(s.SessionDir).Dir() {
				return
			}
		}
	}

	s.Workspace = media.NewPersistentWorkspace(s.SessionDir)
}

// EnsureWorkspace returns the workspace, initializing it if needed.
func (s *Session) EnsureWorkspace() media.Workspace {
	if s.Workspace == nil {
		s.InitWorkspace()
	}
	return s.Workspace
}

// AddAttachment registers a new attachment in the session document.
func (s *Session) AddAttachment(a media.Attachment) {
	for _, existing := range s.Doc.Attachments {
		if existing.ID == a.ID {
			return
		}
	}
	s.Doc.Attachments = append(s.Doc.Attachments, a)
}

// GetAttachment resolves an attachment by ID or file name.
func (s *Session) GetAttachment(id string) (media.Attachment, string, error) {
	ws := s.EnsureWorkspace()
	if ws == nil {
		return media.Attachment{}, "", fmt.Errorf("workspace not initialized")
	}
	a, found := media.ResolveRef(s.Doc.Attachments, id)
	if !found {
		return media.Attachment{}, "", fmt.Errorf("attachment not found: %s", id)
	}
	return a, filepath.Join(ws.Dir(), a.FileName), nil
}

// mediaBaseDir returns the directory where session media files are stored.
// It is the session media dir (sessionDir/media).
func (s *Session) mediaBaseDir() string {
	if ws := s.EnsureWorkspace(); ws != nil {
		return ws.Dir()
	}
	return ""
}

// ModelCaps returns the capability set for the session's current model.
// Results are cached per (provider, model). Invalidate by calling
// InvalidateCaps() after a model switch.
func (s *Session) ModelCaps() goai_provider.ModelCapabilities {
	inf := s.CurrentInference()
	key := inf.Provider + "/" + inf.Model
	if s.capsCacheKey == key {
		return s.capsCache
	}
	s.capsCacheKey = key
	s.capsCache = goai_provider.ModelCapabilities{}
	// Capabilities are a pure function of (provider, model) — no credentials needed.
	// Lookup with nil settings constructs the provider shell; BuildGoAIModel
	// returns a GoAI model whose Capabilities() only inspects the model ID.
	prov := provider.Lookup(inf.Provider, nil)
	if prov == nil {
		return s.capsCache
	}
	langModel, _, err := prov.BuildGoAIModel(inf.Model)
	if err != nil {
		return s.capsCache
	}
	s.capsCache = goai_provider.ModelCapabilitiesOf(langModel)
	return s.capsCache
}

// InvalidateCaps clears the cached model capabilities. Call after a model switch.
func (s *Session) InvalidateCaps() {
	s.capsCacheKey = ""
	s.capsCache = goai_provider.ModelCapabilities{}
}

// attachmentByFile returns the attachment for a bare file name.
func (s *Session) attachmentByFile(fileName string) (media.Attachment, bool) {
	for _, a := range s.Doc.Attachments {
		if a.FileName == fileName {
			return a, true
		}
	}
	return media.Attachment{}, false
}

// HasAttachments returns true if the session has any persisted attachments.
func (s *Session) HasAttachments() bool {
	return len(s.Doc.Attachments) > 0
}

// resolveFileReferences scans message text for @file/path patterns and
// @file:<url> patterns, ingests them through the workspace, and replaces
// them with canonical @file:<id> references.
var fileURLPattern = regexp.MustCompile(`@file:https?://\S+`)
var bareURLPattern = regexp.MustCompile(`@https?://\S+`)
var fileRefPattern = regexp.MustCompile(`@file:\S+`)
var barePathPattern = regexp.MustCompile(`@([^\s@]+[./][^\s@]*)`)

func (s *Session) resolveFileReferences(text string) string {
	s.EnsureWorkspace()
	if s.Workspace == nil {
		return text
	}

	ingestSvc := media.NewIngestService(s.Workspace, media.DefaultLimits,
		func() []media.Attachment { return s.Doc.Attachments },
		func(a media.Attachment) { s.AddAttachment(a) },
	)

	// Resolve bare @https://<url> references (no file: prefix)
	text = bareURLPattern.ReplaceAllStringFunc(text, func(match string) string {
		urlStr := strings.TrimPrefix(match, "@")
		attach, err := ingestSvc.Ingest(context.Background(), media.IngestSource{
			Kind: media.IngestSourceKindURL,
			URL:  urlStr,
		})
		if err != nil {
			return match
		}
		return attach.CanonicalRef()
	})

	// Resolve @file:<url> references (explicit file: prefix)
	text = fileURLPattern.ReplaceAllStringFunc(text, func(match string) string {
		urlStr := strings.TrimPrefix(match, "@file:")
		attach, err := ingestSvc.Ingest(context.Background(), media.IngestSource{
			Kind: media.IngestSourceKindURL,
			URL:  urlStr,
		})
		if err != nil {
			return match
		}
		return attach.CanonicalRef()
	})

	// Resolve @file:<path> references (absolute or relative to working dir)
	text = fileRefPattern.ReplaceAllStringFunc(text, func(match string) string {
		relPath := strings.TrimPrefix(match, "@file:")
		var absPath string
		if filepath.IsAbs(relPath) {
			absPath = relPath
		} else {
			absPath = filepath.Join(s.Doc.Config.WorkingDir, relPath)
		}
		attach, err := ingestSvc.Ingest(context.Background(), media.IngestSource{
			Kind: media.IngestSourceKindFile,
			Path: absPath,
		})
		if err != nil {
			return match // leave original reference on error
		}
		return attach.CanonicalRef()
	})

	// Resolve bare @<path> references (e.g. @website/architecture.png)
	// Runs last so it only catches refs not already handled by the patterns above.
	text = barePathPattern.ReplaceAllStringFunc(text, func(match string) string {
		relPath := strings.TrimPrefix(match, "@")
		// Skip if it looks like a capability ref (skill:, agent:, tool:, file:)
		// Those would have been handled already, but guard against edge cases.
		for _, prefix := range []string{"skill:", "agent:", "tool:", "file:"} {
			if strings.HasPrefix(relPath, prefix) {
				return match
			}
		}
		var absPath string
		if filepath.IsAbs(relPath) {
			absPath = relPath
		} else {
			absPath = filepath.Join(s.Doc.Config.WorkingDir, relPath)
		}
		attach, err := ingestSvc.Ingest(context.Background(), media.IngestSource{
			Kind: media.IngestSourceKindFile,
			Path: absPath,
		})
		if err != nil {
			return match // leave original reference on error
		}
		return attach.CanonicalRef()
	})

	return text
}
