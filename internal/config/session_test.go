package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewSessionDocKeepsInitialConfigIndependent(t *testing.T) {
	cfg := SessionConfig{
		Tools:  []string{"read"},
		Skills: []CapabilityRef{{Scope: "global", Name: "review"}},
		Agents: []CapabilityRef{{Scope: "global", Name: "researcher"}},
	}
	doc := NewSessionDoc(cfg)

	doc.Config.Tools[0] = "bash"
	doc.Config.Skills[0] = CapabilityRef{Scope: "global", Name: "plan"}
	doc.Config.Agents[0] = CapabilityRef{Scope: "global", Name: "coder"}

	if doc.Initial.Tools[0] != "read" || doc.Initial.Skills[0].Name != "review" || doc.Initial.Agents[0].Name != "researcher" {
		t.Fatalf("initial config mutated with current config: %+v", doc.Initial)
	}
}

func TestParseAuthorizationMode(t *testing.T) {
	for _, value := range []AuthorizationMode{AuthorizationAuto, AuthorizationAskOnWrite, AuthorizationAskForAll, AuthorizationEndOnWrite, AuthorizationEndOnAll} {
		got, err := ParseAuthorizationMode(string(value))
		if err != nil || got != value {
			t.Fatalf("value=%q got=%q err=%v", value, got, err)
		}
	}
	if _, err := ParseAuthorizationMode("wrong"); err == nil {
		t.Fatal("expected invalid mode error")
	}
}

func TestSessionStorageUsesFolderAndChatJSON(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}
	doc := NewSessionDoc(SessionConfig{})

	if err := SaveSessionDoc(RootSessionDir(paths, "newest"), doc, nil); err != nil {
		t.Fatalf("SaveSessionDoc failed: %v", err)
	}
	want := filepath.Join(root, "newest", "chat.json")
	if got := SessionFilePath(RootSessionDir(paths, "newest")); got != want {
		t.Fatalf("SessionFilePath() = %q, want %q", got, want)
	}
	chatInfo, err := os.Stat(want)
	if err != nil {
		t.Fatalf("chat.json was not created: %v", err)
	}
	dirInfo, err := os.Stat(filepath.Dir(want))
	if err != nil {
		t.Fatalf("session folder was not created: %v", err)
	}
	if !dirInfo.ModTime().Equal(chatInfo.ModTime()) {
		t.Fatalf("folder mtime %v does not match chat.json mtime %v", dirInfo.ModTime(), chatInfo.ModTime())
	}
	if _, err := LoadSessionDoc(RootSessionDir(paths, "newest")); err != nil {
		t.Fatalf("LoadSessionDoc failed: %v", err)
	}
}

func TestListSessionsSortsByChatJSONModTime(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}
	for _, name := range []string{"older", "newer"} {
		if err := SaveSessionDoc(RootSessionDir(paths, name), NewSessionDoc(SessionConfig{}), nil); err != nil {
			t.Fatalf("save %s: %v", name, err)
		}
	}
	older := time.Now().Add(-time.Hour)
	if err := os.Chtimes(SessionFilePath(RootSessionDir(paths, "older")), older, older); err != nil {
		t.Fatalf("set older chat time: %v", err)
	}

	sessions := ListSessions(paths)
	if len(sessions) != 2 {
		t.Fatalf("ListSessions returned %d sessions, want 2", len(sessions))
	}
	if sessions[0].Name != "newer" || sessions[1].Name != "older" {
		t.Fatalf("unexpected order: %q, %q", sessions[0].Name, sessions[1].Name)
	}
}

func TestRemoveNonPersistentSessions(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	// Create a persistent session (persist: true).
	persistCfg := SessionConfig{}
	persistCfg.Persist = true
	if err := SaveSessionDoc(RootSessionDir(paths, "persisted"), NewSessionDoc(persistCfg), nil); err != nil {
		t.Fatalf("save persisted: %v", err)
	}

	// Create a non-persistent session (persist: false).
	nonPersistCfg := SessionConfig{}
	nonPersistCfg.Persist = false
	if err := SaveSessionDoc(RootSessionDir(paths, "no-save"), NewSessionDoc(nonPersistCfg), nil); err != nil {
		t.Fatalf("save no-save: %v", err)
	}

	removed, err := RemoveNonPersistentSessions(paths, "")
	if err != nil {
		t.Fatalf("RemoveNonPersistentSessions: %v", err)
	}

	// The non-persistent session should be removed.
	if len(removed) != 1 || removed[0] != "no-save" {
		t.Fatalf("expected [no-save] to be removed, got %v", removed)
	}

	// The persistent session should remain.
	if _, err := os.Stat(RootSessionDir(paths, "persisted")); err != nil {
		t.Fatalf("persisted session should remain: %v", err)
	}
	// The non-persistent session should be gone.
	if _, err := os.Stat(RootSessionDir(paths, "no-save")); !os.IsNotExist(err) {
		t.Fatalf("no-save session should be removed, but exists")
	}
}

func TestRemoveNonPersistentSessionsSkipsActiveSession(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	// Create a non-persistent session (persist: false) — this is the active one.
	nonPersistCfg := SessionConfig{}
	nonPersistCfg.Persist = false
	activeDir := RootSessionDir(paths, "active")
	if err := SaveSessionDoc(activeDir, NewSessionDoc(nonPersistCfg), nil); err != nil {
		t.Fatalf("save active: %v", err)
	}

	// Create another non-persistent session that should be removed.
	otherCfg := SessionConfig{}
	otherCfg.Persist = false
	if err := SaveSessionDoc(RootSessionDir(paths, "other"), NewSessionDoc(otherCfg), nil); err != nil {
		t.Fatalf("save other: %v", err)
	}

	removed, err := RemoveNonPersistentSessions(paths, activeDir)
	if err != nil {
		t.Fatalf("RemoveNonPersistentSessions: %v", err)
	}

	// Only "other" should be removed, not the active session.
	if len(removed) != 1 || removed[0] != "other" {
		t.Fatalf("expected [other] to be removed, got %v", removed)
	}

	// The active non-persistent session should remain.
	if _, err := os.Stat(activeDir); err != nil {
		t.Fatalf("active session should remain: %v", err)
	}
	// The other non-persistent session should be gone.
	if _, err := os.Stat(RootSessionDir(paths, "other")); !os.IsNotExist(err) {
		t.Fatalf("other session should be removed, but exists")
	}
}

// --- Task 1.1: Session Identity and Child Execution Links ---

func TestNewSessionDocRootIdentity(t *testing.T) {
	doc := NewSessionDoc(SessionConfig{})

	if doc.Identity.ID == "" {
		t.Fatal("root session ID is empty")
	}
	if doc.Identity.RootID != doc.Identity.ID {
		t.Fatalf("root session RootID %q != ID %q", doc.Identity.RootID, doc.Identity.ID)
	}
	if doc.Identity.ParentID != "" {
		t.Fatalf("root session ParentID should be empty, got %q", doc.Identity.ParentID)
	}
	if doc.Identity.ParentToolCallID != "" {
		t.Fatalf("root session ParentToolCallID should be empty, got %q", doc.Identity.ParentToolCallID)
	}
	if doc.Identity.Depth != 0 {
		t.Fatalf("root session Depth should be 0, got %d", doc.Identity.Depth)
	}
}

func TestNewSessionDocMetaTimestampsOnly(t *testing.T) {
	doc := NewSessionDoc(SessionConfig{})

	if doc.Meta.CreatedAt == "" {
		t.Fatal("CreatedAt is empty")
	}
	if doc.Meta.UpdatedAt == "" {
		t.Fatal("UpdatedAt is empty")
	}
}

func TestChildSessionIdentityConstruction(t *testing.T) {
	child := SessionIdentity{
		ID:               "child-123",
		ParentID:         "parent-456",
		RootID:           "root-789",
		ParentToolCallID: "call-abc",
		Depth:            1,
	}

	if child.ID != "child-123" {
		t.Fatalf("unexpected child ID: %q", child.ID)
	}
	if child.ParentID != "parent-456" {
		t.Fatalf("unexpected ParentID: %q", child.ParentID)
	}
	if child.RootID != "root-789" {
		t.Fatalf("unexpected RootID: %q", child.RootID)
	}
	if child.ParentToolCallID != "call-abc" {
		t.Fatalf("unexpected ParentToolCallID: %q", child.ParentToolCallID)
	}
	if child.Depth != 1 {
		t.Fatalf("unexpected Depth: %d", child.Depth)
	}
}

func TestChildSessionIdentityDoesNotMutateConfig(t *testing.T) {
	cfg := SessionConfig{
		Tools: []string{"read"},
	}
	doc := NewSessionDoc(cfg)

	// Override identity to simulate a child session
	doc.Identity = SessionIdentity{
		ID:               "child",
		ParentID:         "parent",
		RootID:           "root",
		ParentToolCallID: "call-1",
		Depth:            1,
	}

	// Config should be untouched
	if len(doc.Config.Tools) != 1 || doc.Config.Tools[0] != "read" {
		t.Fatalf("Config mutated by identity change: %+v", doc.Config)
	}
}

func TestToolExecutionChildFieldsOmittedForNonAgent(t *testing.T) {
	tc := ToolCallEntry{
		ID:   "tc-1",
		Type: "tool_use",
	}
	tc.Instruction.Name = "read_file"
	tc.Execution.Status = "success"
	tc.Execution.Result = "file content"

	data, err := json.Marshal(tc)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	jsonStr := string(data)

	if contains(jsonStr, "child_session_id") {
		t.Fatalf("non-agent tool should omit child_session_id: %s", jsonStr)
	}
	if contains(jsonStr, "child_session_name") {
		t.Fatalf("non-agent tool should omit child_session_name: %s", jsonStr)
	}
}

func TestToolExecutionChildFieldsRoundTrip(t *testing.T) {
	tc := ToolCallEntry{
		ID:   "tc-agent",
		Type: "tool_use",
	}
	tc.Instruction.Name = "call_agent"
	tc.Execution.Status = "success"
	tc.Execution.ChildSessionID = "child-session-id"
	tc.Execution.ChildSessionName = "trader-abc123"

	data, err := json.Marshal(tc)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var decoded ToolCallEntry
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if decoded.Execution.ChildSessionID != "child-session-id" {
		t.Fatalf("ChildSessionID mismatch: %q", decoded.Execution.ChildSessionID)
	}
	if decoded.Execution.ChildSessionName != "trader-abc123" {
		t.Fatalf("ChildSessionName mismatch: %q", decoded.Execution.ChildSessionName)
	}
}

func TestSessionDocRoundTripWithIdentity(t *testing.T) {
	doc := NewSessionDoc(SessionConfig{})
	doc.Identity = SessionIdentity{
		ID:               "child-1",
		ParentID:         "parent-1",
		RootID:           "root-1",
		ParentToolCallID: "call-1",
		Depth:            2,
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var decoded SessionDoc
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if decoded.Identity.ID != "child-1" {
		t.Fatalf("Identity.ID mismatch: %q", decoded.Identity.ID)
	}
	if decoded.Identity.ParentID != "parent-1" {
		t.Fatalf("Identity.ParentID mismatch: %q", decoded.Identity.ParentID)
	}
	if decoded.Identity.RootID != "root-1" {
		t.Fatalf("Identity.RootID mismatch: %q", decoded.Identity.RootID)
	}
	if decoded.Identity.ParentToolCallID != "call-1" {
		t.Fatalf("Identity.ParentToolCallID mismatch: %q", decoded.Identity.ParentToolCallID)
	}
	if decoded.Identity.Depth != 2 {
		t.Fatalf("Identity.Depth mismatch: %d", decoded.Identity.Depth)
	}
}

func TestSaveLoadSessionPreservesIdentity(t *testing.T) {
	root := t.TempDir()
	paths := Paths{Sessions: root}

	doc := NewSessionDoc(SessionConfig{})
	doc.Identity = SessionIdentity{
		ID:               "persisted-child",
		ParentID:         "persisted-parent",
		RootID:           "persisted-root",
		ParentToolCallID: "persisted-call",
		Depth:            1,
	}

	if err := SaveSessionDoc(RootSessionDir(paths, "test-session"), doc, nil); err != nil {
		t.Fatalf("SaveSessionDoc failed: %v", err)
	}

	loaded, err := LoadSessionDoc(RootSessionDir(paths, "test-session"))
	if err != nil {
		t.Fatalf("LoadSessionDoc failed: %v", err)
	}

	if loaded.Identity.ID != "persisted-child" {
		t.Fatalf("loaded Identity.ID mismatch: %q", loaded.Identity.ID)
	}
	if loaded.Identity.ParentID != "persisted-parent" {
		t.Fatalf("loaded Identity.ParentID mismatch: %q", loaded.Identity.ParentID)
	}
	if loaded.Identity.RootID != "persisted-root" {
		t.Fatalf("loaded Identity.RootID mismatch: %q", loaded.Identity.RootID)
	}
	if loaded.Identity.Depth != 1 {
		t.Fatalf("loaded Identity.Depth mismatch: %d", loaded.Identity.Depth)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr ||
		func() bool {
			for i := 0; i <= len(s)-len(substr); i++ {
				if s[i:i+len(substr)] == substr {
					return true
				}
			}
			return false
		}())
}

// --- Task 2.1: Parent-Relative Session Location Primitives ---

func TestValidateSessionNameAcceptsValidNames(t *testing.T) {
	for _, name := range []string{"my-session", "trader-abc123", "inline-call-456", "session_1"} {
		if err := ValidateSessionName(name); err != nil {
			t.Fatalf("ValidateSessionName(%q) = %v, want nil", name, err)
		}
	}
}

func TestValidateSessionNameRejectsInvalidNames(t *testing.T) {
	cases := []struct {
		name string
	}{
		{""},
		{"/absolute/path"},
		{"../escape"},
		{"./relative"},
		{"sub/dir"},
		{"sub\\dir"},
	}
	for _, tc := range cases {
		if err := ValidateSessionName(tc.name); err == nil {
			t.Fatalf("ValidateSessionName(%q) = nil, want error", tc.name)
		}
	}
}

func TestRootSessionDir(t *testing.T) {
	p := Paths{Sessions: "/home/user/.config/squid-os/sessions"}
	want := "/home/user/.config/squid-os/sessions/my-session"
	if got := RootSessionDir(p, "my-session"); got != want {
		t.Fatalf("RootSessionDir() = %q, want %q", got, want)
	}
}

func TestChildSessionDir(t *testing.T) {
	parentDir := "/home/user/.config/squid-os/sessions/my-session"
	childName := "trader-abc123"
	want := "/home/user/.config/squid-os/sessions/my-session/agents/trader-abc123"
	if got := ChildSessionDir(parentDir, childName); got != want {
		t.Fatalf("ChildSessionDir() = %q, want %q", got, want)
	}
}

func TestGrandchildSessionDirRecursive(t *testing.T) {
	rootDir := "/sessions/my-session"
	child := ChildSessionDir(rootDir, "child-1")
	wantChild := "/sessions/my-session/agents/child-1"
	if child != wantChild {
		t.Fatalf("child dir = %q, want %q", child, wantChild)
	}

	grandchild := ChildSessionDir(child, "grandchild-1")
	wantGrandchild := "/sessions/my-session/agents/child-1/agents/grandchild-1"
	if grandchild != wantGrandchild {
		t.Fatalf("grandchild dir = %q, want %q", grandchild, wantGrandchild)
	}
}

func TestSessionFilePath(t *testing.T) {
	dir := "/sessions/my-session"
	want := "/sessions/my-session/chat.json"
	if got := SessionFilePath(dir); got != want {
		t.Fatalf("SessionFilePath() = %q, want %q", got, want)
	}
}

func TestSaveLoadSessionDocRejectsEmptyDirectory(t *testing.T) {
	if err := SaveSessionDoc("", NewSessionDoc(SessionConfig{}), nil); err == nil {
		t.Fatal("SaveSessionDoc accepted an empty session directory")
	}
	if _, err := LoadSessionDoc(""); err == nil {
		t.Fatal("LoadSessionDoc accepted an empty session directory")
	}
}

func TestSaveLoadSessionDoc(t *testing.T) {
	root := t.TempDir()
	sessionDir := filepath.Join(root, "agents", "child-session")
	doc := NewSessionDoc(SessionConfig{})
	doc.Identity = SessionIdentity{
		ID:               "child-id",
		ParentID:         "parent-id",
		RootID:           "root-id",
		ParentToolCallID: "call-1",
		Depth:            1,
	}

	if err := SaveSessionDoc(sessionDir, doc, nil); err != nil {
		t.Fatalf("SaveSessionDoc failed: %v", err)
	}

	wantPath := filepath.Join(sessionDir, "chat.json")
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("chat.json not created at %q: %v", wantPath, err)
	}

	loaded, err := LoadSessionDoc(sessionDir)
	if err != nil {
		t.Fatalf("LoadSessionDoc failed: %v", err)
	}

	if loaded.Identity.ID != "child-id" {
		t.Fatalf("loaded Identity.ID = %q, want %q", loaded.Identity.ID, "child-id")
	}
	if loaded.Identity.ParentID != "parent-id" {
		t.Fatalf("loaded Identity.ParentID = %q, want %q", loaded.Identity.ParentID, "parent-id")
	}
	if loaded.Identity.Depth != 1 {
		t.Fatalf("loaded Identity.Depth = %d, want 1", loaded.Identity.Depth)
	}
}

func TestSaveLoadSessionDocRecursiveChild(t *testing.T) {
	root := t.TempDir()
	parentDir := filepath.Join(root, "parent-session")
	childDir := ChildSessionDir(parentDir, "child-1")
	grandchildDir := ChildSessionDir(childDir, "grandchild-1")

	// Save root
	rootDoc := NewSessionDoc(SessionConfig{})
	if err := SaveSessionDoc(parentDir, rootDoc, nil); err != nil {
		t.Fatalf("save root: %v", err)
	}

	// Save child
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{ID: "child", ParentID: rootDoc.Identity.ID, RootID: rootDoc.Identity.ID, Depth: 1}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	// Save grandchild
	gcDoc := NewSessionDoc(SessionConfig{})
	gcDoc.Identity = SessionIdentity{ID: "gc", ParentID: "child", RootID: rootDoc.Identity.ID, Depth: 2}
	if err := SaveSessionDoc(grandchildDir, gcDoc, nil); err != nil {
		t.Fatalf("save grandchild: %v", err)
	}

	// Verify paths
	if _, err := os.Stat(filepath.Join(parentDir, "chat.json")); err != nil {
		t.Fatalf("root chat.json missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(childDir, "chat.json")); err != nil {
		t.Fatalf("child chat.json missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(grandchildDir, "chat.json")); err != nil {
		t.Fatalf("grandchild chat.json missing: %v", err)
	}

	// Load grandchild
	loaded, err := LoadSessionDoc(grandchildDir)
	if err != nil {
		t.Fatalf("LoadSessionDoc grandchild: %v", err)
	}
	if loaded.Identity.Depth != 2 {
		t.Fatalf("grandchild depth = %d, want 2", loaded.Identity.Depth)
	}
}

func TestResolvedDirectorySaveLoad(t *testing.T) {
	root := t.TempDir()
	p := Paths{Sessions: root}
	sessionDir := RootSessionDir(p, "resolved-directory-test")

	doc := NewSessionDoc(SessionConfig{})
	if err := SaveSessionDoc(sessionDir, doc, nil); err != nil {
		t.Fatalf("SaveSessionDoc failed: %v", err)
	}

	path := SessionFilePath(sessionDir)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("chat.json not at expected path %q: %v", path, err)
	}

	loaded, err := LoadSessionDoc(sessionDir)
	if err != nil {
		t.Fatalf("LoadSessionDoc failed: %v", err)
	}
	if loaded.Identity.ID != doc.Identity.ID {
		t.Fatalf("loaded ID mismatch: %q != %q", loaded.Identity.ID, doc.Identity.ID)
	}
}

func TestNestedSaveDoesNotTouchGlobalSessions(t *testing.T) {
	// SaveSessionDoc on a child directory should not write into Paths.Sessions
	globalSessions := t.TempDir()
	p := Paths{Sessions: globalSessions}

	// Use a temp dir to avoid collisions
	tmpParent := t.TempDir()
	tmpChildDir := ChildSessionDir(tmpParent, "child")

	doc := NewSessionDoc(SessionConfig{})
	if err := SaveSessionDoc(tmpChildDir, doc, nil); err != nil {
		t.Fatalf("SaveSessionDoc failed: %v", err)
	}

	// Global sessions dir should be empty
	entries, err := os.ReadDir(globalSessions)
	if err != nil {
		t.Fatalf("ReadDir global sessions: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("global sessions dir should be empty, got %d entries", len(entries))
	}

	// Child dir should have the file
	if _, err := os.Stat(SessionFilePath(tmpChildDir)); err != nil {
		t.Fatalf("child chat.json not found: %v", err)
	}

	// p is unused except to prove globalSessions stays untouched
	_ = p
}

// --- Task 3.3: LoadChildSession ---

func TestLoadChildSessionSuccess(t *testing.T) {
	root := t.TempDir()
	parentDir := filepath.Join(root, "parent-session")

	// Create parent doc
	parentDoc := NewSessionDoc(SessionConfig{})
	parentDoc.Identity = SessionIdentity{ID: "parent-id", RootID: "parent-id", Depth: 0}
	if err := SaveSessionDoc(parentDir, parentDoc, nil); err != nil {
		t.Fatalf("save parent: %v", err)
	}

	// Create child doc
	childName := "trader-tc-123"
	childDir := ChildSessionDir(parentDir, childName)
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{
		ID:               "child-id",
		ParentID:         "parent-id",
		RootID:           "parent-id",
		ParentToolCallID: "tc-123",
		Depth:            1,
	}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	// Create tool call with child link
	toolCall := ToolCallEntry{
		ID: "tc-123",
	}
	toolCall.Instruction.Name = "call_agent"
	toolCall.Execution.ChildSessionID = "child-id"
	toolCall.Execution.ChildSessionName = childName

	// Load child via parent link
	loaded, resolvedDir, err := LoadChildSession(parentDir, parentDoc, toolCall)
	if err != nil {
		t.Fatalf("LoadChildSession failed: %v", err)
	}

	if loaded.Identity.ID != "child-id" {
		t.Fatalf("loaded child ID = %q, want %q", loaded.Identity.ID, "child-id")
	}
	if loaded.Identity.ParentID != "parent-id" {
		t.Fatalf("loaded child ParentID = %q, want %q", loaded.Identity.ParentID, "parent-id")
	}
	if loaded.Identity.RootID != "parent-id" {
		t.Fatalf("loaded child RootID = %q, want %q", loaded.Identity.RootID, "parent-id")
	}
	if loaded.Identity.Depth != 1 {
		t.Fatalf("loaded child Depth = %d, want 1", loaded.Identity.Depth)
	}
	if resolvedDir != childDir {
		t.Fatalf("resolved childDir = %q, want %q", resolvedDir, childDir)
	}
}

func TestLoadChildSessionMissingChildName(t *testing.T) {
	parentDoc := NewSessionDoc(SessionConfig{})
	toolCall := ToolCallEntry{ID: "tc-1"}
	toolCall.Instruction.Name = "read_file"
	// No child fields set

	_, _, err := LoadChildSession("/tmp/parent", parentDoc, toolCall)
	if err == nil {
		t.Fatal("expected error for missing child name, got nil")
	}
	if !strings.Contains(err.Error(), "no child session name") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestLoadChildSessionFileAbsent(t *testing.T) {
	parentDoc := NewSessionDoc(SessionConfig{})
	toolCall := ToolCallEntry{ID: "tc-1"}
	toolCall.Execution.ChildSessionName = "missing-child"

	_, _, err := LoadChildSession("/tmp/nonexistent-parent", parentDoc, toolCall)
	if err == nil {
		t.Fatal("expected error for absent child file, got nil")
	}
}

func TestLoadChildSessionChildIDMismatch(t *testing.T) {
	root := t.TempDir()
	parentDir := filepath.Join(root, "parent-session")

	parentDoc := NewSessionDoc(SessionConfig{})
	parentDoc.Identity = SessionIdentity{ID: "parent-id", RootID: "parent-id", Depth: 0}

	childName := "trader-tc-123"
	childDir := ChildSessionDir(parentDir, childName)
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{
		ID:               "wrong-child-id", // mismatch
		ParentID:         "parent-id",
		RootID:           "parent-id",
		ParentToolCallID: "tc-123",
		Depth:            1,
	}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	toolCall := ToolCallEntry{ID: "tc-123"}
	toolCall.Execution.ChildSessionID = "child-id"
	toolCall.Execution.ChildSessionName = childName

	_, _, err := LoadChildSession(parentDir, parentDoc, toolCall)
	if err == nil {
		t.Fatal("expected error for child ID mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "child ID mismatch") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestLoadChildSessionParentIDMismatch(t *testing.T) {
	root := t.TempDir()
	parentDir := filepath.Join(root, "parent-session")

	parentDoc := NewSessionDoc(SessionConfig{})
	parentDoc.Identity = SessionIdentity{ID: "parent-id", RootID: "parent-id", Depth: 0}

	childName := "trader-tc-123"
	childDir := ChildSessionDir(parentDir, childName)
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{
		ID:               "child-id",
		ParentID:         "wrong-parent-id", // mismatch
		RootID:           "parent-id",
		ParentToolCallID: "tc-123",
		Depth:            1,
	}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	toolCall := ToolCallEntry{ID: "tc-123"}
	toolCall.Execution.ChildSessionID = "child-id"
	toolCall.Execution.ChildSessionName = childName

	_, _, err := LoadChildSession(parentDir, parentDoc, toolCall)
	if err == nil {
		t.Fatal("expected error for ParentID mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "ParentID mismatch") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestLoadChildSessionRootIDMismatch(t *testing.T) {
	root := t.TempDir()
	parentDir := filepath.Join(root, "parent-session")

	parentDoc := NewSessionDoc(SessionConfig{})
	parentDoc.Identity = SessionIdentity{ID: "parent-id", RootID: "parent-root-id", Depth: 0}

	childName := "trader-tc-123"
	childDir := ChildSessionDir(parentDir, childName)
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{
		ID:               "child-id",
		ParentID:         "parent-id",
		RootID:           "wrong-root-id", // mismatch
		ParentToolCallID: "tc-123",
		Depth:            1,
	}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	toolCall := ToolCallEntry{ID: "tc-123"}
	toolCall.Execution.ChildSessionID = "child-id"
	toolCall.Execution.ChildSessionName = childName

	_, _, err := LoadChildSession(parentDir, parentDoc, toolCall)
	if err == nil {
		t.Fatal("expected error for RootID mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "RootID mismatch") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestLoadChildSessionParentToolCallIDMismatch(t *testing.T) {
	root := t.TempDir()
	parentDir := filepath.Join(root, "parent-session")

	parentDoc := NewSessionDoc(SessionConfig{})
	parentDoc.Identity = SessionIdentity{ID: "parent-id", RootID: "parent-id", Depth: 0}

	childName := "trader-tc-123"
	childDir := ChildSessionDir(parentDir, childName)
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{
		ID:               "child-id",
		ParentID:         "parent-id",
		RootID:           "parent-id",
		ParentToolCallID: "tc-999", // mismatch
		Depth:            1,
	}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	toolCall := ToolCallEntry{ID: "tc-123"}
	toolCall.Execution.ChildSessionID = "child-id"
	toolCall.Execution.ChildSessionName = childName

	_, _, err := LoadChildSession(parentDir, parentDoc, toolCall)
	if err == nil {
		t.Fatal("expected error for ParentToolCallID mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "ParentToolCallID mismatch") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestLoadChildSessionDepthMismatch(t *testing.T) {
	root := t.TempDir()
	parentDir := filepath.Join(root, "parent-session")

	parentDoc := NewSessionDoc(SessionConfig{})
	parentDoc.Identity = SessionIdentity{ID: "parent-id", RootID: "parent-id", Depth: 0}

	childName := "trader-tc-123"
	childDir := ChildSessionDir(parentDir, childName)
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{
		ID:               "child-id",
		ParentID:         "parent-id",
		RootID:           "parent-id",
		ParentToolCallID: "tc-123",
		Depth:            5, // wrong depth; should be 1
	}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	toolCall := ToolCallEntry{ID: "tc-123"}
	toolCall.Execution.ChildSessionID = "child-id"
	toolCall.Execution.ChildSessionName = childName

	_, _, err := LoadChildSession(parentDir, parentDoc, toolCall)
	if err == nil {
		t.Fatal("expected error for depth mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "Depth mismatch") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestLoadChildSessionGrandchildRecursive(t *testing.T) {
	root := t.TempDir()
	parentDir := filepath.Join(root, "parent-session")

	// Create parent doc (depth 0)
	parentDoc := NewSessionDoc(SessionConfig{})
	parentDoc.Identity = SessionIdentity{ID: "parent-id", RootID: "root-id", Depth: 0}
	if err := SaveSessionDoc(parentDir, parentDoc, nil); err != nil {
		t.Fatalf("save parent: %v", err)
	}

	// Create child doc (depth 1)
	childName := "trader-tc-1"
	childDir := ChildSessionDir(parentDir, childName)
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{
		ID:               "child-id",
		ParentID:         "parent-id",
		RootID:           "root-id",
		ParentToolCallID: "tc-1",
		Depth:            1,
	}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	// Create grandchild doc (depth 2)
	grandchildName := "inline-tc-2"
	grandchildDir := ChildSessionDir(childDir, grandchildName)
	grandchildDoc := NewSessionDoc(SessionConfig{})
	grandchildDoc.Identity = SessionIdentity{
		ID:               "grandchild-id",
		ParentID:         "child-id",
		RootID:           "root-id",
		ParentToolCallID: "tc-2",
		Depth:            2,
	}
	if err := SaveSessionDoc(grandchildDir, grandchildDoc, nil); err != nil {
		t.Fatalf("save grandchild: %v", err)
	}

	// Load grandchild via child's tool call
	childToolCall := ToolCallEntry{ID: "tc-2"}
	childToolCall.Execution.ChildSessionID = "grandchild-id"
	childToolCall.Execution.ChildSessionName = grandchildName

	loaded, resolvedDir, err := LoadChildSession(childDir, childDoc, childToolCall)
	if err != nil {
		t.Fatalf("LoadChildSession grandchild failed: %v", err)
	}

	if loaded.Identity.ID != "grandchild-id" {
		t.Fatalf("loaded grandchild ID = %q, want %q", loaded.Identity.ID, "grandchild-id")
	}
	if loaded.Identity.Depth != 2 {
		t.Fatalf("loaded grandchild Depth = %d, want 2", loaded.Identity.Depth)
	}
	if resolvedDir != grandchildDir {
		t.Fatalf("resolved grandchildDir = %q, want %q", resolvedDir, grandchildDir)
	}
}

func TestLoadChildSessionDoesNotScanGlobalSessions(t *testing.T) {
	// Verify that LoadChildSession resolves via parentDir, not via global sessions.
	// It should not call ListSessions or scan the global sessions directory.
	root := t.TempDir()
	parentDir := filepath.Join(root, "isolated-parent")

	parentDoc := NewSessionDoc(SessionConfig{})
	parentDoc.Identity = SessionIdentity{ID: "p", RootID: "p", Depth: 0}

	childName := "trader-tc-1"
	childDir := ChildSessionDir(parentDir, childName)
	childDoc := NewSessionDoc(SessionConfig{})
	childDoc.Identity = SessionIdentity{
		ID:               "c",
		ParentID:         "p",
		RootID:           "p",
		ParentToolCallID: "tc-1",
		Depth:            1,
	}
	if err := SaveSessionDoc(childDir, childDoc, nil); err != nil {
		t.Fatalf("save child: %v", err)
	}

	toolCall := ToolCallEntry{ID: "tc-1"}
	toolCall.Execution.ChildSessionID = "c"
	toolCall.Execution.ChildSessionName = childName

	// LoadChildSession uses parentDir directly — it never touches a global sessions path.
	loaded, _, err := LoadChildSession(parentDir, parentDoc, toolCall)
	if err != nil {
		t.Fatalf("LoadChildSession failed: %v", err)
	}
	if loaded.Identity.ID != "c" {
		t.Fatalf("loaded ID = %q, want %q", loaded.Identity.ID, "c")
	}
}

func TestRemoveNonPersistentSessionsConservativeClassification(t *testing.T) {
	cases := []struct {
		name   string
		json   string
		remove bool
	}{
		{"missing_file", "", false},
		{"missing_config", `{}`, false},
		{"missing_persist", `{"config":{}}`, false},
		{"null_document", `null`, false},
		{"null_config", `{"config":null}`, false},
		{"null_persist", `{"config":{"persist":null}}`, false},
		{"malformed", `{"config":{"persist":false}`, false},
		{"trailing_garbage", `{"config":{"persist":false}} junk`, false},
		{"string", `{"config":{"persist":"false"}}`, false},
		{"number", `{"config":{"persist":0}}`, false},
		{"array", `{"config":{"persist":[]}}`, false},
		{"duplicate_persist", `{"config":{"persist":true,"persist":false}}`, false},
		{"duplicate_config", `{"config":{"persist":true},"config":{"persist":false}}`, false},
		{"escaped_duplicate", `{"config":{"persist":true,"\u0070ersist":false}}`, false},
		{"persistent", `{"config":{"persist":true}}`, false},
		{"explicit_false", `{"config":{"persist": false }}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paths := Paths{Sessions: t.TempDir()}
			dir := RootSessionDir(paths, "candidate")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if tc.json != "" {
				if err := os.WriteFile(SessionFilePath(dir), []byte(tc.json), 0600); err != nil {
					t.Fatal(err)
				}
			}
			removed, err := RemoveNonPersistentSessions(paths, "")
			if err != nil {
				t.Fatal(err)
			}
			if tc.remove {
				if len(removed) != 1 || removed[0] != "candidate" {
					t.Fatalf("removed = %v", removed)
				}
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatalf("expected removal, stat: %v", err)
				}
			} else {
				if len(removed) != 0 {
					t.Fatalf("removed ambiguous session: %v", removed)
				}
				if _, err := os.Stat(dir); err != nil {
					t.Fatal(err)
				}
				if tc.json != "" {
					data, err := os.ReadFile(SessionFilePath(dir))
					if err != nil || string(data) != tc.json {
						t.Fatalf("document changed: %q, %v", data, err)
					}
				}
			}
		})
	}
}

func TestRemoveNonPersistentSessionsRechecksAfterLock(t *testing.T) {
	paths := Paths{Sessions: t.TempDir()}
	dir := RootSessionDir(paths, "promoted")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(SessionFilePath(dir), []byte(`{"config":{"persist":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	called := false
	var opened *SessionLock
	removed, err := removeNonPersistentSessions(paths, "", func(candidate string) (*SessionLock, error) {
		called = true
		if candidate != dir {
			t.Fatalf("unexpected candidate %q", candidate)
		}
		// This callback runs after the initial false classification, but before
		// acquisition of the real OS lock. No goroutines or sleeps are needed.
		if err := os.WriteFile(SessionFilePath(dir), []byte(`{"config":{"persist":true}}`), 0600); err != nil {
			t.Fatal(err)
		}
		var err error
		opened, err = NewSessionLock(candidate)
		if err == nil {
			t.Cleanup(func() { _ = opened.Close() })
		}
		return opened, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("pre-lock boundary not reached")
	}
	if len(removed) != 0 {
		t.Fatalf("removed promoted session: %v", removed)
	}
	data, err := os.ReadFile(SessionFilePath(dir))
	if err != nil || string(data) != `{"config":{"persist":true}}` {
		t.Fatalf("promoted document not preserved: %q, %v", data, err)
	}
	if opened.f != nil {
		t.Fatal("cleanup did not close lock after recheck")
	}
}
