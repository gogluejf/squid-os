package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"squid-os/internal/config"

	goai_provider "github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/vllm"
)

func init() {
	Register(config.ProviderVLLM, func(settings *config.ProviderSettings) Provider {
		return newVLLMProvider(settings)
	})
}

type VLLMProvider struct {
	settings *config.ProviderSettings
}

func newVLLMProvider(settings *config.ProviderSettings) *VLLMProvider {
	if settings == nil {
		settings = &config.ProviderSettings{}
	}
	return &VLLMProvider{settings: settings}
}

func (v *VLLMProvider) Name() string            { return config.ProviderVLLM }
func (v *VLLMProvider) Dialect() config.Dialect { return config.DialectOpenAICompatible }
func (v *VLLMProvider) SupportedAuth() []config.AuthMethod {
	return []config.AuthMethod{config.AuthNone, config.AuthAPIKey}
}
func (v *VLLMProvider) StaticModels() []ModelEntry { return nil }
func (v *VLLMProvider) DefaultBaseURL() string     { return "http://localhost:8000" }
func (v *VLLMProvider) RequiresBaseURL() bool      { return true }

// RequestProviderOptions sends both thinking knobs, always aligned.
//
// Different chat templates on this vLLM instance honour different ones:
// Qwen 3.5/3.6, GLM, and Gemma gate thinking on `enable_thinking`, while
// Muse Glimmer ignores it entirely and only reads `reasoning_effort`
// (default `xhigh`, which made thinking effectively always-on). Qwen 3.8 reads
// both, with `enable_thinking: false` winning. Extra kwargs are harmless —
// vLLM passes unknown template kwargs through and each template ignores the
// ones it doesn't use — so send both rather than matching per-model.
//
// Muse only: when thinking is off, also send a top-level
// `thinking_token_budget` of 16 so vLLM force-closes the `to=self` channel
// after a tiny plan instead of letting `reasoning_effort: "low"` ramble.
// This is a top-level request field, not a template kwarg, and vLLM only
// accepts it when the server was started with a matching `--reasoning-config`
// (the Muse presets do; other models would HTTP 400), so it must stay
// Muse-gated. 16, not 0: a hard cutoff at 0 can confuse the channel-scoped
// template, a tiny budget keeps the switch in-distribution.
func (v *VLLMProvider) RequestProviderOptions(model string, thinking bool) map[string]any {
	effort := "low"
	if thinking {
		effort = "xhigh"
	}
	opts := map[string]any{
		"chat_template_kwargs": map[string]any{
			"enable_thinking":  thinking,
			"reasoning_effort": effort,
		},
	}
	if !thinking && strings.Contains(strings.ToLower(model), "muse") {
		opts["thinking_token_budget"] = 16
	}
	return opts
}

func (v *VLLMProvider) StartDeviceAuth() (string, string, error) {
	return "", "", fmt.Errorf("vllm: device auth not supported")
}
func (v *VLLMProvider) PollDeviceAuth() error { return fmt.Errorf("vllm: device auth not supported") }
func (v *VLLMProvider) StartOAuth(redirectURI string) (string, error) {
	return "", fmt.Errorf("vllm: OAuth not supported")
}
func (v *VLLMProvider) FinishOAuth(code, redirectURI string) error {
	return fmt.Errorf("vllm: OAuth not supported")
}
func (v *VLLMProvider) GetCredentials() *config.ProviderCreds { return v.settings.Credentials }
func (v *VLLMProvider) GetDeviceAuthID() string               { return "" }
func (v *VLLMProvider) SetDeviceState(id, code string)        {}

func (v *VLLMProvider) BuildGoAIModel(model string) (goai_provider.LanguageModel, bool, error) {
	if model == "" {
		return nil, false, fmt.Errorf("vllm: no model configured")
	}
	base := normalizeOpenAICompatBaseURL(v.settings.BaseURL, v.DefaultBaseURL())
	var opts []vllm.Option
	opts = append(opts, vllm.WithBaseURL(base))
	if v.settings.Credentials != nil && v.settings.Credentials.ActiveAuthMethod == config.AuthAPIKey && v.settings.Credentials.APIKey != "" {
		opts = append(opts, vllm.WithAPIKey(v.settings.Credentials.APIKey))
	}
	// vLLM is commonly used here with Qwen-style models that can emit reasoning
	// inline in normal text rather than as native reasoning chunks. Return true so
	// engine can enable text reasoning parsing when the global setting allows it.
	return vllm.Chat(model, opts...), true, nil
}

func (v *VLLMProvider) ListModels(ctx context.Context) ([]ModelEntry, error) {
	base := normalizeOpenAICompatBaseURL(v.settings.BaseURL, v.DefaultBaseURL())
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/models", nil)
	if err != nil {
		return nil, err
	}
	if v.settings.Credentials != nil && v.settings.Credentials.ActiveAuthMethod == config.AuthAPIKey && v.settings.Credentials.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+v.settings.Credentials.APIKey)
	}

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("vllm models endpoint returned %d", resp.StatusCode)
	}

	var result struct {
		Data []struct {
			ID          string `json:"id"`
			MaxModelLen int    `json:"max_model_len"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	models := make([]ModelEntry, 0, len(result.Data))
	for _, m := range result.Data {
		models = append(models, ModelEntry{
			ID:            m.ID,
			ContextLength: m.MaxModelLen,
		})
	}
	return models, nil
}

func (v *VLLMProvider) ModelDetails(ctx context.Context, modelID string) *ModelEntry {
	return &ModelEntry{ID: modelID, Provider: config.ProviderVLLM}
}
