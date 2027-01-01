package provider

import (
	"reflect"
	"testing"

	"squid-os/internal/config"
)

func TestVLLMThinkingOptionsSendBothKnobsAligned(t *testing.T) {
	p := GetByName(config.ProviderVLLM)
	if p == nil {
		t.Fatal("vllm provider is not registered")
	}

	// Both knobs are always sent so templates that read only one of them still
	// get a working toggle. The model name is intentionally ignored here —
	// except for the Muse thinking_token_budget, which is Muse-only
	// (see TestVLLMThinkingOffSendsMuseTokenBudget).
	cases := []struct {
		model    string
		thinking bool
		want     map[string]any
	}{
		{
			model:    "unsloth/Qwen3.6-27B-NVFP4",
			thinking: false,
			want: map[string]any{
				"chat_template_kwargs": map[string]any{
					"enable_thinking":  false,
					"reasoning_effort": "low",
				},
			},
		},
		{
			model:    "unsloth/Qwen3.6-27B-NVFP4",
			thinking: true,
			want: map[string]any{
				"chat_template_kwargs": map[string]any{
					"enable_thinking":  true,
					"reasoning_effort": "xhigh",
				},
			},
		},
		{
			model:    "",
			thinking: false,
			want: map[string]any{
				"chat_template_kwargs": map[string]any{
					"enable_thinking":  false,
					"reasoning_effort": "low",
				},
			},
		},
		{
			model:    "meta-models/Muse-Glimmer-1.5-30B-NVFP4",
			thinking: true,
			want: map[string]any{
				"chat_template_kwargs": map[string]any{
					"enable_thinking":  true,
					"reasoning_effort": "xhigh",
				},
			},
		},
	}

	for _, tc := range cases {
		if got := p.RequestProviderOptions(tc.model, tc.thinking); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("RequestProviderOptions(%q, %t) = %#v, want %#v", tc.model, tc.thinking, got, tc.want)
		}
	}
}

func TestVLLMThinkingOffSendsMuseTokenBudget(t *testing.T) {
	p := GetByName(config.ProviderVLLM)
	if p == nil {
		t.Fatal("vllm provider is not registered")
	}

	// Thinking off on a Muse model: force-close the to=self channel after a
	// tiny plan. 16, not 0 — a hard cutoff can confuse the channel-scoped
	// template.
	want := map[string]any{
		"chat_template_kwargs": map[string]any{
			"enable_thinking":  false,
			"reasoning_effort": "low",
		},
		"thinking_token_budget": 16,
	}
	for _, model := range []string{
		"meta-models/Muse-Glimmer-1.5-30B-NVFP4",
		"MUSE-GLIMMER-1.5-30B",
		"meta-models/Muse-Glimmer-1.5-30B-NVFP4-assistant",
	} {
		if got := p.RequestProviderOptions(model, false); !reflect.DeepEqual(got, want) {
			t.Errorf("RequestProviderOptions(%q, false) = %#v, want %#v", model, got, want)
		}
	}
}

func TestVLLMTokenBudgetNeverSentForNonMuseOrThinkingOn(t *testing.T) {
	p := GetByName(config.ProviderVLLM)
	if p == nil {
		t.Fatal("vllm provider is not registered")
	}

	for _, tc := range []struct {
		model    string
		thinking bool
	}{
		// Non-Muse models: their servers have no matching --reasoning-config,
		// and vLLM returns HTTP 400 if the field is sent.
		{"unsloth/Qwen3.6-27B-NVFP4", false},
		{"unsloth/Qwen3.8-27B-NVFP4", false},
		{"nvidia/Qwen3.6-27B-NVFP4", false},
		{"GadflyII/GLM-4.7-Flash-NVFP4", false},
		{"LilaRest/gemma-4-31B-it-NVFP4-turbo", false},
		{"", false},
		// Muse with thinking on: no cap.
		{"meta-models/Muse-Glimmer-1.5-30B-NVFP4", true},
	} {
		got := p.RequestProviderOptions(tc.model, tc.thinking)
		if budget, ok := got["thinking_token_budget"]; ok {
			t.Errorf("RequestProviderOptions(%q, %t) sent thinking_token_budget=%v, want it absent", tc.model, tc.thinking, budget)
		}
	}
}
