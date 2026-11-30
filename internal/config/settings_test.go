package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeSettings(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoadSettingsMissingVoiceSectionUsesDefaults(t *testing.T) {
	s := LoadSettings(writeSettings(t, `{"provider":"openai","model":"gpt-5.5"}`))

	if s.Voice.VoiceEnabled() {
		t.Fatal("voice should be enabled by default (mode=step)")
	}
	if got, want := s.Voice.Voices["en"], "jane"; got != want {
		t.Fatalf("voices.en = %q, want %q", got, want)
	}
	if got, want := s.Voice.Voices["fr"], "jane"; got != want {
		t.Fatalf("voices.fr = %q, want %q", got, want)
	}
}

func TestLoadSettingsNoSettingsFileUsesVoiceDefaults(t *testing.T) {
	s := LoadSettings(t.TempDir())

	if s.Voice.VoiceEnabled() {
		t.Fatal("voice should be enabled by default (mode=step)")
	}
	if got, want := s.Voice.Voices["en"], "jane"; got != want {
		t.Fatalf("voices.en = %q, want %q", got, want)
	}
	if got, want := s.Voice.Voices["fr"], "jane"; got != want {
		t.Fatalf("voices.fr = %q, want %q", got, want)
	}
}

func TestLoadSettingsPartialVoiceSectionFillsMissingLanguage(t *testing.T) {
	s := LoadSettings(writeSettings(t, `{
		"voice": {
			"mode": "step",
			"voices": {"en": "tom"}
		}
	}`))

	if !s.Voice.VoiceEnabled() {
		t.Fatal("voice should be disabled (mode=off)")
	}
	if got, want := s.Voice.Voices["en"], "tom"; got != want {
		t.Fatalf("voices.en = %q, want %q", got, want)
	}
	if got, want := s.Voice.Voices["fr"], "jane"; got != want {
		t.Fatalf("voices.fr = %q, want %q", got, want)
	}
}

func TestLoadSettingsEmptyVoicesMapFillsDefaults(t *testing.T) {
	s := LoadSettings(writeSettings(t, `{"voice": {"mode": "step", "voices": {}}}`))

	if !s.Voice.VoiceEnabled() {
		t.Fatal("voice should be disabled (mode=off)")
	}
	if got, want := s.Voice.Voices["en"], "jane"; got != want {
		t.Fatalf("voices.en = %q, want %q", got, want)
	}
	if got, want := s.Voice.Voices["fr"], "jane"; got != want {
		t.Fatalf("voices.fr = %q, want %q", got, want)
	}
}

func TestLoadSettingsInvalidVoiceNamePassesThrough(t *testing.T) {
	s := LoadSettings(writeSettings(t, `{
		"voice": {
			"mode": "step",
			"voices": {"en": "not-a-real-voice", "fr": "also-bogus"}
		}
	}`))

	if got, want := s.Voice.Voices["en"], "not-a-real-voice"; got != want {
		t.Fatalf("voices.en = %q, want %q", got, want)
	}
	if got, want := s.Voice.Voices["fr"], "also-bogus"; got != want {
		t.Fatalf("voices.fr = %q, want %q", got, want)
	}
}

func TestLoadSettingsMissingSmartRenameDefaultsToEnabled(t *testing.T) {
	s := LoadSettings(writeSettings(t, `{"provider":"openai","model":"gpt-5.5"}`))
	if !s.SmartRename.Enabled {
		t.Fatal("smart_rename should be enabled by default when missing")
	}
}

func TestLoadSettingsExplicitFalsePreserved(t *testing.T) {
	s := LoadSettings(writeSettings(t, `{"smart_rename": {"enabled": false}}`))
	if s.SmartRename.Enabled {
		t.Fatal("smart_rename should stay false when explicitly set to false")
	}
}

func TestLoadSettingsExplicitTruePreserved(t *testing.T) {
	s := LoadSettings(writeSettings(t, `{"smart_rename": {"enabled": true, "provider": "openai", "model": "gpt-4o-mini"}}`))
	if !s.SmartRename.Enabled {
		t.Fatal("smart_rename should be true when explicitly set to true")
	}
	if s.SmartRename.Provider != "openai" {
		t.Fatalf("provider = %q, want %q", s.SmartRename.Provider, "openai")
	}
	if s.SmartRename.Model != "gpt-4o-mini" {
		t.Fatalf("model = %q, want %q", s.SmartRename.Model, "gpt-4o-mini")
	}
}

func TestLoadSettingsNoSettingsFileDefaultsSmartRenameEnabled(t *testing.T) {
	s := LoadSettings(t.TempDir())
	if !s.SmartRename.Enabled {
		t.Fatal("smart_rename should be enabled by default when no settings file exists")
	}
}

func TestLoadSettingsEmptySmartRenameBlockDefaultsToEnabled(t *testing.T) {
	// An empty smart_rename block (no "enabled" key) should default to enabled.
	s := LoadSettings(writeSettings(t, `{"smart_rename": {}}`))
	if !s.SmartRename.Enabled {
		t.Fatal("smart_rename should be enabled by default when the block is empty")
	}
}

func TestSaveSettingsRoundTripPreservesExplicitFalse(t *testing.T) {
	// An explicit false must survive a save/load round-trip.
	dir := writeSettings(t, `{"smart_rename": {"enabled": false}}`)
	s := LoadSettings(dir)
	if s.SmartRename.Enabled {
		t.Fatal("explicit false should be preserved before save")
	}
	paths := Paths{Root: dir}
	if err := SaveSettings(paths, s); err != nil {
		t.Fatalf("save: %v", err)
	}
	s2 := LoadSettings(dir)
	if s2.SmartRename.Enabled {
		t.Fatal("explicit false should survive a save/load round-trip")
	}
}
