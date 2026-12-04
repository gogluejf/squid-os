package provider

import (
	"context"
	"fmt"

	"squid-os/internal/config"

	goai_provider "github.com/zendev-sh/goai/provider"
	goai_vllm "github.com/zendev-sh/goai/provider/vllm"
)

func init() {
	Register(config.ProviderBasalt, func(settings *config.ProviderSettings) Provider {
		return newBasaltProvider(settings)
	})
}

type BasaltProvider struct {
	settings *config.ProviderSettings
}

func newBasaltProvider(settings *config.ProviderSettings) *BasaltProvider {
	if settings == nil {
		settings = &config.ProviderSettings{}
	}
	return &BasaltProvider{settings: settings}
}

func (b *BasaltProvider) Name() string            { return config.ProviderBasalt }
func (b *BasaltProvider) Dialect() config.Dialect { return config.DialectOpenAICompatible }
func (b *BasaltProvider) SupportedAuth() []config.AuthMethod {
	return []config.AuthMethod{config.AuthNone, config.AuthAPIKey}
}
func (b *BasaltProvider) StaticModels() []ModelEntry { return nil }
func (b *BasaltProvider) DefaultBaseURL() string     { return "http://localhost:8080" }
func (b *BasaltProvider) RequiresBaseURL() bool      { return true }

// RequestProviderOptions maps our thinking toggle onto Basalt's wire fields.
// Basalt reads a top-level enable_thinking and a nested chat_template_kwargs.enable_thinking;
// either being false turns thinking off ("off from any field wins"), while true is the route's
// default. Sending both keeps the switch unambiguous regardless of which form a given model's
// template prefers. Reasoning comes back as native reasoning_content chunks, so no inline-text
// parsing is needed.
func (b *BasaltProvider) RequestProviderOptions(model string, thinking bool) map[string]any {
	return map[string]any{
		"enable_thinking":    thinking,
		"chat_template_kwargs": map[string]any{
			"enable_thinking": thinking,
		},
	}
}

func (b *BasaltProvider) StartDeviceAuth() (string, string, error) {
	return "", "", fmt.Errorf("basalt: device auth not supported")
}
func (b *BasaltProvider) PollDeviceAuth() error { return fmt.Errorf("basalt: device auth not supported") }
func (b *BasaltProvider) StartOAuth(redirectURI string) (string, error) {
	return "", fmt.Errorf("basalt: OAuth not supported")
}
func (b *BasaltProvider) FinishOAuth(code, redirectURI string) error {
	return fmt.Errorf("basalt: OAuth not supported")
}
func (b *BasaltProvider) GetCredentials() *config.ProviderCreds { return b.credentials() }
func (b *BasaltProvider) GetDeviceAuthID() string               { return "" }
func (b *BasaltProvider) SetDeviceState(id, code string)        {}

func (b *BasaltProvider) BuildGoAIModel(model string) (goai_provider.LanguageModel, bool, error) {
	if model == "" {
		return nil, false, fmt.Errorf("basalt: no model configured")
	}
	base := normalizeOpenAICompatBaseURL(b.settings.BaseURL, b.DefaultBaseURL())
	opts := []goai_vllm.Option{goai_vllm.WithBaseURL(base)}
	if creds := b.credentials(); creds != nil && creds.ActiveAuthMethod == config.AuthAPIKey && creds.APIKey != "" {
		opts = append(opts, goai_vllm.WithAPIKey(creds.APIKey))
	}
	// Basalt streams thinking as native reasoning_content chunks (parsed by the compat layer
	// into ChunkReasoning), so inline text-reasoning parsing stays off.
	return goai_vllm.Chat(model, opts...), false, nil
}

func (b *BasaltProvider) ListModels(ctx context.Context) ([]ModelEntry, error) {
	apiKey := ""
	if creds := b.credentials(); creds != nil {
		apiKey = creds.APIKey
	}
	return listOpenAICompatModels(ctx, config.ProviderBasalt, b.baseURL(), apiKey, nil, likelyChatModel)
}

func (b *BasaltProvider) ModelDetails(ctx context.Context, modelID string) *ModelEntry {
	apiKey := ""
	if creds := b.credentials(); creds != nil {
		apiKey = creds.APIKey
	}
	return openAICompatModelDetails(ctx, config.ProviderBasalt, b.baseURL(), apiKey, modelID, nil)
}

func (b *BasaltProvider) baseURL() string {
	if b.settings != nil && b.settings.BaseURL != "" {
		return b.settings.BaseURL
	}
	return b.DefaultBaseURL()
}

func (b *BasaltProvider) credentials() *config.ProviderCreds {
	if b.settings == nil || b.settings.Credentials == nil {
		b.settings = &config.ProviderSettings{Credentials: &config.ProviderCreds{ActiveAuthMethod: config.AuthNone}}
	}
	return b.settings.Credentials
}
