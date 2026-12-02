package provenance_test

import (
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

func TestNormalizeHarness(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"pi@1.0.0", "pi"},
		{"pi-agent@0.2.0", "pi"},
		{"pi-coding-agent", "pi"},
		{"@mariozechner/pi-coding-agent@1.0.0", "pi"},
		{"agy@2.0", "antigravity"},
		{"Antigravity", "antigravity"},
		{"claude", "claude-code"},
		{"Claude-Code@1.5.0", "claude-code"},
		{"@anthropic-ai/claude-code@1.2.3", "claude-code"},
		{"codex", "codex"},
		{"openai-codex", "codex"},
		{"codex-cli", "codex"},
		{"open-code", "opencode"},
		{"deepseek-harness", "dsh"},
		{"cursor@0.50", "cursor"},
		{"codeium-windsurf", "windsurf"},
		{"oh-my-pi", "omp"},
		{"gemini", "gemini-cli"},
		{"@google/gemini-cli@0.3", "gemini-cli"},
		{"github-copilot", "copilot"},
		{"gh-copilot", "copilot"},
		{"copilot-cli", "copilot"},
		{"cline", "cline"},
		{"roo", "roo-code"},
		{"roocode", "roo-code"},
		{"roo-cline", "roo-code"},
		{"kilo", "kilocode"},
		{"kilo-code", "kilocode"},
		{"factory-droid", "droid"},
		{"ampcode", "amp"},
		{"block-goose", "goose"},
		{"charm-crush", "crush"},
		{"aws-kiro", "kiro"},
		{"cn", "continue"},
		{"continue-dev", "continue"},
		{"trae-ide", "trae"},
		{"auggie", "augment"},
		{"qwen", "qwen-code"},
		{"kimi", "kimi-code"},
		{"kimi-cli", "kimi-code"},
		{"tencent-codebuddy", "codebuddy"},
		{"jetbrains-junie", "junie"},
		{"zed-editor", "zed"},
		{"aider", "aider"},
		{"open-hands", "openhands"},
		{"hermes-agent", "hermes"},
		{"CustomHarness@3.1.4", "customharness"},
	}

	for _, tc := range cases {
		if got := provenance.NormalizeHarness(tc.raw); got != tc.want {
			t.Errorf("NormalizeHarness(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestNormalizeModel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{" Anthropic / Claude-Sonnet-4 ", "anthropic/claude-sonnet-4"},
		{"openrouter/google/gemini-2.5-pro", "google/gemini-2.5-pro"},
		{"bedrock/anthropic/claude-sonnet-4", "anthropic/claude-sonnet-4"},
		{"vertex/google-genai/gemini-2.5-flash", "google/gemini-2.5-flash"},
		{"azure/openai/gpt-6-astra", "openai/gpt-6-astra"},
		{"openrouter/x-ai/grok-4", "xai/grok-4"},
		{"claude/claude-opus-4", "anthropic/claude-opus-4"},
		{"google-ai/gemini-2.5-pro", "google/gemini-2.5-pro"},
		{"claude-sonnet-4", "anthropic/claude-sonnet-4"},
		{"o1", "openai/o1"},
		{"o1-mini", "openai/o1-mini"},
		{"o3", "openai/o3"},
		{"o3-mini", "openai/o3-mini"},
		{"o4-mini", "openai/o4-mini"},
		{"GPT-6-Astra", "openai/gpt-6-astra"},
		{"gemini-2.5-pro", "google/gemini-2.5-pro"},
		{"deepseek-r1", "deepseek/deepseek-r1"},
		{"grok-4", "xai/grok-4"},
		{"openrouter/auto", "openrouter/auto"},
		{"my-proxy/custom-model", "my-proxy/custom-model"},
		{"custom-bare-model", "custom-bare-model"},
	}

	for _, tc := range cases {
		got := provenance.NormalizeModel(tc.raw)
		if got != tc.want {
			t.Errorf("NormalizeModel(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		if twice := provenance.NormalizeModel(got); twice != got {
			t.Errorf("NormalizeModel not idempotent for %q: first=%q second=%q", tc.raw, got, twice)
		}
	}
}

func TestValidateModelID(t *testing.T) {
	t.Parallel()

	valid := []string{
		"anthropic/claude-sonnet-4",
		"openrouter/google/gemini-2.5-pro",
		"openai/gpt-5.2:beta@1",
		"a/b",
		"xai/grok+4_fast",
	}
	for _, m := range valid {
		if err := provenance.ValidateModelID(m); err != nil {
			t.Errorf("ValidateModelID(%q) unexpected error: %v", m, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"claude-sonnet-4",
		"anthropic/",
		"/claude",
		"openrouter//gemini",
		"openai/gpt 5",
		" anthropic/claude",
		"anthropic/claude\t",
		"anthropic/-bad",
		"-bad/model",
		"<provider>/<model-id>",
	}
	for _, m := range invalid {
		if err := provenance.ValidateModelID(m); err == nil {
			t.Errorf("ValidateModelID(%q) expected error, got nil", m)
		}
	}
}
