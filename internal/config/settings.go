package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// AuthorizationMode controls when tool authorization is required and whether
// the caller asks interactively or ends non-interactive execution.
type AuthorizationMode string

const (
	AuthorizationAuto       AuthorizationMode = "auto"
	AuthorizationAskOnWrite AuthorizationMode = "ask-on-write"
	AuthorizationAskForAll  AuthorizationMode = "ask-for-all"
	AuthorizationEndOnWrite AuthorizationMode = "end-on-write"
	AuthorizationEndOnAll   AuthorizationMode = "end-on-all"
)

func ParseAuthorizationMode(value string) (AuthorizationMode, error) {
	mode := AuthorizationMode(value)
	switch mode {
	case AuthorizationAuto, AuthorizationAskOnWrite, AuthorizationAskForAll, AuthorizationEndOnWrite, AuthorizationEndOnAll:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid authorization mode %q", value)
	}
}

// ValidateAuthorization returns the normalized authorization mode, falling back to auto.
func (s Settings) ValidateAuthorization() AuthorizationMode {
	mode, err := ParseAuthorizationMode(s.Authorization)
	if err != nil {
		return AuthorizationAuto
	} else if mode == AuthorizationEndOnWrite {
		return AuthorizationAskOnWrite
	} else if mode == AuthorizationEndOnAll {
		return AuthorizationAskForAll
	}
	return mode
}

// ThinkingConfig groups thinking-related settings.
type ThinkingConfig struct {
	// Enabled requests reasoning/thinking mode from the active provider/backend.
	// How this is expressed on the wire is provider-specific.
	Enabled bool `json:"enabled"`

	// ParseReasoningFromText enables local parsing of reasoning embedded in text
	// when Thinking is on and the provider/backend can return inline reasoning
	// rather than native reasoning chunks (for example some Qwen-style setups when serving without reasoning parser directly in the template).
	ParseReasoningFromText bool `json:"parse_reasoning_from_text"`
}

// SmartRenameConfig controls automatic session naming.
// When enabled (default), the model is called after the first user message
// to suggest a concise session name. The naming model is resolved from these
// optional overrides or falls back to the session's current model.
type SmartRenameConfig struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider,omitempty"` // empty = use session provider
	Model    string `json:"model,omitempty"`    // empty = use session model
}

// FileSearchConfig controls bounded filesystem searches for file completion.
// Default roots are the working directory only.
type FileSearchConfig struct {
	Roots      []string `json:"roots"`       // directories to search (default: working directory)
	MaxDepth   int      `json:"max_depth"`   // max directory depth from each root (default: 3)
	MaxResults int      `json:"max_results"` // max files returned (default: 50)
	Ignore     []string `json:"ignore"`      // directory names to skip
}

type Settings struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`

	// Thinking config: enables reasoning mode and optional inline parsing.
	Thinking ThinkingConfig `json:"thinking"`

	SystemPromptFile    string `json:"system_prompt_file"`
	MaxHistory          int    `json:"max_history"`
	LastSessionName     string `json:"last_session_name"`
	AutoLoadLastSession bool   `json:"auto_load_last_session"`
	ContextWindow       int    `json:"context_window"`
	ContextCompaction   bool   `json:"context_compaction"`
	MaxToolResultTokens int    `json:"max_tool_result_tokens"`
	DebugEnabled        bool   `json:"debug_enabled"`
	Authorization       string `json:"authorization"` // auto | ask-on-write | ask-for-all
	// Domain directories — relative to home, resolved by Paths
	ProjectDir string `json:"project_dir"` // default: "src"
	MemoryDir  string `json:"memory_dir"`  // default: "memory"
	TempFolder string `json:"temp_folder"` // default: "tmp"
	// FileSearch configures file completion in the composer.
	FileSearch FileSearchConfig `json:"file_search"`

	// Paste configures paste behavior in the composer.
	PasteConfig PasteConfig `json:"paste"`

	// MediaModel is the provider/model used for autonomous media inspection
	// (e.g. "openai/gpt-4o"). Empty means inspection is not available.
	MediaModel string `json:"media_model"`

	// Voice configures spoken output.
	Voice Voice `json:"voice"`

	// SmartRename configures automatic session naming.
	SmartRename SmartRenameConfig `json:"smart_rename"`
}

// PasteConfig controls paste behavior in the composer.
type PasteConfig struct {
	// LargeTextBytes is the byte threshold above which pasted text is
	// stored as a text attachment instead of being inserted directly.
	// Default: 32 KiB (32768 bytes).
	LargeTextBytes int `json:"large_text_bytes"`
}

// NarrationMode controls when assistant text is spoken.
type NarrationMode string

const (
	NarrationOff  NarrationMode = "off"  // voice disabled
	NarrationStep NarrationMode = "step" // speak every assistant message
	NarrationTurn NarrationMode = "turn" // speak only the final assistant message
)

// VoiceEnabled reports whether voice output is active (mode != off).
func (v Voice) VoiceEnabled() bool { return v.Mode != NarrationOff }

// Voice configures spoken output via the local squid-tts server.
type Voice struct {
	// Mode is the single source of truth: "off", "step", or "turn".
	Mode NarrationMode `json:"mode"`

	// Voices maps language code to TTS voice name (e.g. "en" -> "jane").
	// Invalid names pass through; the TTS server validates at request time.
	Voices map[string]string `json:"voices"`
}

const (
	defaultVoiceLangEN = "en"
	defaultVoiceLangFR = "fr"
	defaultVoiceName   = "jane"
)

// NormalizeVoice fills missing/partial voice sections with defaults:
// mode=step, voices.en=jane, voices.fr=jane. Existing values are kept.
func (s *Settings) NormalizeVoice() {
	if s.Voice.Mode == "" {
		s.Voice.Mode = NarrationOff
	} else if s.Voice.Mode != NarrationOff && s.Voice.Mode != NarrationStep && s.Voice.Mode != NarrationTurn {
		s.Voice.Mode = NarrationOff
	}
	if s.Voice.Voices == nil {
		s.Voice.Voices = make(map[string]string)
	}
	for _, lang := range []string{defaultVoiceLangEN, defaultVoiceLangFR} {
		if s.Voice.Voices[lang] == "" {
			s.Voice.Voices[lang] = defaultVoiceName
		}
	}
}

// LoadSettings loads settings.json from the given config directory.
//
// Smart rename defaults to enabled: the default is initialized BEFORE JSON
// decoding so that a missing "smart_rename" block (or missing "enabled" key)
// yields enabled=true, while an explicit "enabled": false in the file is
// preserved (the JSON overwrites the default). This makes "absent block AND
// absent enabled default true, explicit false survives save/load" hold without
// inspecting raw JSON keys.
func LoadSettings(cfgDir string) Settings {
	var s Settings
	// Initialize the smart-rename default before decoding so an absent block
	// defaults to enabled, but an explicit value in the file wins.
	s.SmartRename.Enabled = true
	data, err := os.ReadFile(filepath.Join(cfgDir, "settings.json"))
	if err != nil {
		s.NormalizeVoice()
		return s
	}
	_ = json.Unmarshal(data, &s)
	s.NormalizeVoice()
	return s
}

// SaveSettings writes settings.json
func SaveSettings(p Paths, s Settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p.SettingsFile(), data, 0644)
}
