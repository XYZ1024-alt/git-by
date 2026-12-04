package provenance_test

import (
	"strings"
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
		{"agy@2.0", "agy"},
		{"antigravity-cli@1.5.21", "agy"},
		{"Antigravity", "antigravity"},
		{"antigravity-ide@2.0", "antigravity"},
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
		{"gemini/gemini-4-carbon-high", "google/gemini-4-carbon-high"},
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

func TestSanitizers(t *testing.T) {
	t.Parallel()

	t.Run("SanitizeToken", func(t *testing.T) {
		valid := []struct {
			raw  string
			want string
		}{
			{"go-test", "go-test"},
			{"  golangci-lint  ", "golangci-lint"},
			{"\truff@0.1\t", "ruff@0.1"},
			{"openai/gpt-5.2:beta+1", "openai/gpt-5.2:beta+1"},
			{strings.Repeat("a", 128), strings.Repeat("a", 128)},
		}
		for _, tc := range valid {
			got, ok := provenance.SanitizeToken(tc.raw)
			if !ok || got != tc.want {
				t.Errorf("SanitizeToken(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
			}
		}

		invalid := []string{
			"",
			"   ",
			"bad token",
			"bad\ttoken",
			"evil\nCo-authored-by: Bot",
			"evil\r\n",
			"evil\n",
			"<script>",
			"a<b>c",
			"-leading-dash",
			"@leading-at",
			"ctrl\x00byte",
			"esc\x1b[31m",
			strings.Repeat("a", 129),
		}
		for _, raw := range invalid {
			if got, ok := provenance.SanitizeToken(raw); ok || got != "" {
				t.Errorf("SanitizeToken(%q) = (%q, %v), want (\"\", false)", raw, got, ok)
			}
		}
	})

	t.Run("SanitizeModel", func(t *testing.T) {
		valid := []struct {
			raw  string
			want string
		}{
			{"  claude-sonnet-4  ", "anthropic/claude-sonnet-4"},
			{"GPT-5", "openai/gpt-5"},
			{"openrouter/google/gemini-2.5-pro", "google/gemini-2.5-pro"},
			{"ollama/llama3:8b", "ollama/llama3:8b"},
			{"custom-bare-model", "custom-bare-model"},
		}
		for _, tc := range valid {
			got, ok := provenance.SanitizeModel(tc.raw)
			if !ok || got != tc.want {
				t.Errorf("SanitizeModel(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
			}
		}

		invalid := []string{
			"",
			"   ",
			"Anthropic / Claude-Sonnet-4",
			"anthropic/claude-sonnet-4\nX-Agent-Reviewer: evil/model",
			"anthropic/claude-sonnet-4\r\n",
			"<provider>/<model>",
			"anthropic/",
			"/claude",
			"openrouter//gemini",
			"anthropic/-bad",
			"-bad-bare",
			"bad model",
			"ctrl\x07bell",
			strings.Repeat("a", 129),
			"claude-" + strings.Repeat("x", 115), // exceeds 128 bytes after prepending "anthropic/"
		}
		for _, raw := range invalid {
			if got, ok := provenance.SanitizeModel(raw); ok || got != "" {
				t.Errorf("SanitizeModel(%q) = (%q, %v), want (\"\", false)", raw, got, ok)
			}
		}
	})

	t.Run("SanitizeHarness", func(t *testing.T) {
		valid := []struct {
			raw  string
			want string
		}{
			{"cursor", "cursor"},
			{"  agy  ", "agy"},
			{"agy@2.0.1", "agy@2.0.1"},
			{"antigravity-cli@1.5.21", "agy@1.5.21"},
			{"antigravity-ide@2.0.1", "antigravity@2.0.1"},
			{"Claude-Code@1.0.0", "claude-code@1.0.0"},
			{"claude@1.2.3-beta+1", "claude-code@1.2.3-beta+1"},
			{"@anthropic-ai/claude-code@1.2.3", "claude-code@1.2.3"},
			{"@anthropic-ai/claude-code", "claude-code"},
			{"CustomHarness@3.1.4", "customharness@3.1.4"},
		}
		for _, tc := range valid {
			got, ok := provenance.SanitizeHarness(tc.raw)
			if !ok || got != tc.want {
				t.Errorf("SanitizeHarness(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
			}
		}

		invalid := []string{
			"",
			"   ",
			"claude@",
			"@",
			"@1.0.0",
			"@unknown/pkg",
			"claude@1.0@2.0",
			"claude@1.0/bad",
			"bad harness",
			"cursor\nX-Evil: 1",
			"cursor\r\n",
			"cursor<evil>",
			"-bad",
			strings.Repeat("a", 129),
		}
		for _, raw := range invalid {
			if got, ok := provenance.SanitizeHarness(raw); ok || got != "" {
				t.Errorf("SanitizeHarness(%q) = (%q, %v), want (\"\", false)", raw, got, ok)
			}
		}
	})
}
