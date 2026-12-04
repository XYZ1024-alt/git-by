package provenance_test

import (
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

func hasViolationRule(vs []provenance.Violation, rule provenance.ViolationRule) bool {
	for _, v := range vs {
		if v.Rule == rule {
			return true
		}
	}
	return false
}

func TestCheckCommitCompliance_ValidCommits(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input provenance.CommitCheckInput
	}{
		{
			name: "pure human commit",
			input: provenance.CommitCheckInput{
				Hash:       "1111111",
				Subject:    "chore: update readme",
				AuthorName: "Shelby Miller",
				Body:       "Signed-off-by: Shelby Miller <shelby@example.com>\nCo-authored-by: Jean-Claude <jc@example.com>\n",
			},
		},
		{
			name: "full git-by relay commit",
			input: provenance.CommitCheckInput{
				Hash:       "2222222",
				Subject:    "feat: add auth",
				AuthorName: "Ada by claude-sonnet-4",
				Body: "Assisted-by: pi:claude-sonnet-4 [golangci-lint] [go-test]\n" +
					"X-Agent-Planner: openai/o3\n" +
					"X-Agent-Implementer: anthropic/claude-sonnet-4\n" +
					"X-Agent-Reviewer: google/gemini-2.5-pro\n" +
					"X-Agent-Harness: pi@1.0.0\n",
			},
		},
		{
			name: "planner-only commit",
			input: provenance.CommitCheckInput{
				Hash:       "3333333",
				AuthorName: "Ada by o3",
				Body:       "Assisted-by: pi:o3\nX-Agent-Planner: openai/o3\nX-Agent-Harness: pi@1.0.0\n",
			},
		},
		{
			name: "reviewer-only commit",
			input: provenance.CommitCheckInput{
				Hash:       "4444444",
				AuthorName: "Ada",
				Body:       "X-Agent-Reviewer: openai/o3\n",
			},
		},
		{
			name: "trailers-only mode preserves human author",
			input: provenance.CommitCheckInput{
				Hash:       "5555555",
				AuthorName: "Ada Lovelace",
				Body:       "Assisted-by: claude-code:claude-sonnet-4\nX-Agent-Implementer: anthropic/claude-sonnet-4\nX-Agent-Harness: claude\n",
			},
		},
		{
			name: "kernel-style Assisted-by only",
			input: provenance.CommitCheckInput{
				Hash:       "6666666",
				AuthorName: "Linus",
				Body:       "Assisted-by: cursor:anthropic/claude-sonnet-4 [go-test]\n",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if vs := provenance.CheckCommitCompliance(tc.input, provenance.CheckPolicy{}); len(vs) != 0 {
				t.Fatalf("expected 0 violations, got %+v", vs)
			}
		})
	}
}

func TestCheckCommitCompliance_CoreViolations(t *testing.T) {
	t.Parallel()

	t.Run("AI Co-authored-by and Signed-off-by variants", func(t *testing.T) {
		badCoAuthors := []string{
			"Claude <noreply@anthropic.com>",
			"Claude Code <noreply@anthropic.com>",
			"Copilot <175+Copilot@users.noreply.github.com>",
			"Cursor <cursoragent@cursor.com>",
			"aider <aider@aider.chat>",
			"OpenAI Codex <codex@openai.com>",
			"Some Bot [bot] <bot@example.com>",
			"Devin <devin@devin.ai>",
		}
		for _, co := range badCoAuthors {
			vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
				Hash: "aaa",
				Body: "Co-authored-by: " + co + "\n",
			}, provenance.CheckPolicy{})
			if !hasViolationRule(vs, provenance.RuleAICoAuthoredBy) {
				t.Errorf("Co-authored-by %q: expected %s, got %+v", co, provenance.RuleAICoAuthoredBy, vs)
			}

			vs2 := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
				Hash: "bbb",
				Body: "Signed-off-by: " + co + "\n",
			}, provenance.CheckPolicy{})
			if !hasViolationRule(vs2, provenance.RuleAISignedOffBy) {
				t.Errorf("Signed-off-by %q: expected %s, got %+v", co, provenance.RuleAISignedOffBy, vs2)
			}
		}
	})

	t.Run("empty trailer, duplicate scalar trailer, invalid model ID", func(t *testing.T) {
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "ccc",
			Body: "Assisted-by: pi:bad model\n" +
				"X-Agent-Planner: o3\n" +
				"X-Agent-Planner: openai/o3\n" +
				"X-Agent-Reviewer:\n",
		}, provenance.CheckPolicy{})
		for _, wantRule := range []provenance.ViolationRule{
			provenance.RuleEmptyTrailer,
			provenance.RuleDuplicateTrailer,
			provenance.RuleInvalidModelID,
		} {
			if !hasViolationRule(vs, wantRule) {
				t.Errorf("expected violation rule %s in %+v", wantRule, vs)
			}
		}
	})

	t.Run("X-Agent-* vs Assisted-by and Author consistency", func(t *testing.T) {
		// Missing Assisted-by when X-Agent-Implementer is set.
		vsMissingAssisted := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "d1",
			Body: "X-Agent-Implementer: anthropic/claude-sonnet-4\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vsMissingAssisted, provenance.RuleAssistedByMismatch) {
			t.Errorf("expected %s, got %+v", provenance.RuleAssistedByMismatch, vsMissingAssisted)
		}

		// Model mismatch between Assisted-by and X-Agent-Implementer.
		vsModelMismatch := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "d2",
			Body: "Assisted-by: pi:gpt-6-astra\nX-Agent-Implementer: anthropic/claude-sonnet-4\nX-Agent-Harness: pi@1.0.0\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vsModelMismatch, provenance.RuleAssistedByMismatch) {
			t.Errorf("expected %s, got %+v", provenance.RuleAssistedByMismatch, vsModelMismatch)
		}

		// Harness mismatch & missing harness prefix.
		vsHarnessMismatch := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "d3",
			Body: "Assisted-by: cursor:claude-sonnet-4\nX-Agent-Implementer: anthropic/claude-sonnet-4\nX-Agent-Harness: pi@1.0.0\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vsHarnessMismatch, provenance.RuleHarnessMismatch) {
			t.Errorf("expected %s, got %+v", provenance.RuleHarnessMismatch, vsHarnessMismatch)
		}

		vsNoPrefix := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "d4",
			Body: "Assisted-by: claude-sonnet-4\nX-Agent-Implementer: anthropic/claude-sonnet-4\nX-Agent-Harness: pi@1.0.0\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vsNoPrefix, provenance.RuleHarnessMismatch) {
			t.Errorf("expected %s when Assisted-by lacks harness prefix, got %+v", provenance.RuleHarnessMismatch, vsNoPrefix)
		}

		// Author model mismatch.
		vsAuthorMismatch := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash:       "d5",
			AuthorName: "Ada by gpt-6-astra",
			Body:       "Assisted-by: pi:claude-sonnet-4\nX-Agent-Implementer: anthropic/claude-sonnet-4\nX-Agent-Harness: pi\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vsAuthorMismatch, provenance.RuleAuthorModelMismatch) {
			t.Errorf("expected %s, got %+v", provenance.RuleAuthorModelMismatch, vsAuthorMismatch)
		}
	})
}

func TestCheckCommitCompliance_Policies(t *testing.T) {
	t.Parallel()

	// RequireProvenance on human commit.
	vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
		Hash:       "p1",
		AuthorName: "Human",
	}, provenance.CheckPolicy{RequireProvenance: true})
	if !hasViolationRule(vs, provenance.RuleMissingProvenance) {
		t.Errorf("expected %s, got %+v", provenance.RuleMissingProvenance, vs)
	}

	// RequireTrailersOnAI on author-only AI commit.
	vs = provenance.CheckCommitCompliance(provenance.CommitCheckInput{
		Hash:       "p2",
		AuthorName: "Human by gpt-6-astra",
	}, provenance.CheckPolicy{RequireTrailersOnAI: true})
	if !hasViolationRule(vs, provenance.RuleMissingTrailersOnAI) {
		t.Errorf("expected %s, got %+v", provenance.RuleMissingTrailersOnAI, vs)
	}

	// RequireHarness, RequireReviewer, AllowedProviders, AllowedModels, AllowedHarnesses, RequiredTools.
	aiInput := provenance.CommitCheckInput{
		Hash:       "p3",
		AuthorName: "Ada by claude-sonnet-4",
		Body:       "Assisted-by: claude-sonnet-4 [rg]\nX-Agent-Implementer: anthropic/claude-sonnet-4\n",
	}
	policy := provenance.CheckPolicy{
		RequireHarness:   true,
		RequireReviewer:  true,
		AllowedProviders: []string{"openai"},
		AllowedModels:    []string{"openai/gpt-6-astra"},
		RequiredTools:    []string{"go-test"},
	}
	vs = provenance.CheckCommitCompliance(aiInput, policy)
	for _, wantRule := range []provenance.ViolationRule{
		provenance.RuleMissingHarness,
		provenance.RuleMissingReviewer,
		provenance.RuleDisallowedProvider,
		provenance.RuleDisallowedModel,
		provenance.RuleMissingRequiredTool,
	} {
		if !hasViolationRule(vs, wantRule) {
			t.Errorf("expected %s in %+v", wantRule, vs)
		}
	}

	// AllowedHarnesses violation + normalized pass.
	vsBadHar := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
		Hash: "p4",
		Body: "Assisted-by: cursor:claude-sonnet-4 [go-test]\nX-Agent-Implementer: anthropic/claude-sonnet-4\nX-Agent-Harness: cursor@0.50\n",
	}, provenance.CheckPolicy{AllowedHarnesses: []string{"pi"}})
	if !hasViolationRule(vsBadHar, provenance.RuleDisallowedHarness) {
		t.Errorf("expected %s, got %+v", provenance.RuleDisallowedHarness, vsBadHar)
	}

	vsGoodPolicy := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
		Hash:       "p5",
		AuthorName: "Ada by claude-sonnet-4",
		Body: "Assisted-by: agy:claude-sonnet-4 [go-test] [golangci-lint]\n" +
			"X-Agent-Implementer: anthropic/claude-sonnet-4\n" +
			"X-Agent-Reviewer: openai/o3\n" +
			"X-Agent-Harness: agy@2.0\n",
	}, provenance.CheckPolicy{
		RequireProvenance:   true,
		RequireTrailersOnAI: true,
		RequireHarness:      true,
		RequireReviewer:     true,
		AllowedProviders:    []string{"anthropic", "openai"},
		AllowedModels:       []string{"anthropic/claude-sonnet-4", "o3"},
		AllowedHarnesses:    []string{"antigravity-cli"},
		RequiredTools:       []string{"go-test"},
	})
	if len(vsGoodPolicy) != 0 {
		t.Fatalf("expected 0 violations with normalized policy pass, got %+v", vsGoodPolicy)
	}
}

func TestCheckCommitCompliance_ColonTaggedRoundTrip(t *testing.T) {
	t.Parallel()

	models := []string{
		"ollama/llama3:8b",
		"bedrock/anthropic.claude-3-5-sonnet-20241022-v2:0",
		"openrouter/anthropic/claude-3.5-sonnet:free",
		"ollama/custom-model:custom-tag",
	}

	for _, model := range models {
		for _, harness := range []string{"", "pi@1.0.0"} {
			meta := provenance.Metadata{
				Implementers: []string{model},
				Harness:      harness,
				Tools:        []string{"go-test"},
			}
			var bodyLines string
			for _, tr := range meta.Trailers() {
				bodyLines += tr.String() + "\n"
			}
			vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
				Hash:       "roundtrip",
				AuthorName: meta.FormatAuthorName("Ada Lovelace"),
				Body:       bodyLines,
			}, provenance.CheckPolicy{})
			if len(vs) != 0 {
				t.Errorf("model=%q harness=%q round-trip produced violations: %+v\nbody:\n%s", model, harness, vs, bodyLines)
			}
		}
	}

	customRoundTrips := []provenance.Metadata{
		{Harness: "customharness", Implementers: []string{"mistral/7b-instruct"}},
		{Harness: "customharness", Implementers: []string{"mistral/7b-instruct"}, Tools: []string{"go-test"}},
		{Harness: "devin", Implementers: []string{"mistral/7b-instruct"}},
		{Harness: "my-agent", Implementers: []string{"meta-llama/3.1-70b"}},
		{Harness: "my-agent@2.0", Implementers: []string{"meta-llama/3.1-70b"}, Tools: []string{"golangci-lint", "go-test"}},
		{Harness: "my-agent", Implementers: []string{"custom/chat"}},
	}
	for _, meta := range customRoundTrips {
		var bodyLines string
		for _, tr := range meta.Trailers() {
			bodyLines += tr.String() + "\n"
		}
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash:       "custom-roundtrip",
			AuthorName: meta.FormatAuthorName("Ada Lovelace"),
			Body:       bodyLines,
		}, provenance.CheckPolicy{})
		if len(vs) != 0 {
			t.Errorf("meta=%+v round-trip produced violations: %+v\nbody:\n%s", meta, vs, bodyLines)
		}
	}
}

func TestCheckCommitCompliance_HumanCoAuthorsWithAINameSubstrings(t *testing.T) {
	t.Parallel()

	humanCoAuthors := []string{
		"Devin Brooks <dbrooks@example.com>",
		"Cursor Lee <clee@example.com>",
		"Gemini Patel <gpatel@example.com>",
		"Claude Monet <cmonet@example.com>",
		"Aider Smith <asmith@example.com>",
		"Jean-Claude Van Damme <jcvd@example.com>",
		"Zed Shaw <zed@example.com>",
		"Pi Patel <ppatel@example.com>",
		"Alice Smith <alice@cursor.com>",
		"Bob Lee <bob@google.com>",
	}

	for _, co := range humanCoAuthors {
		for _, bodyPrefix := range []string{
			"",
			"X-Agent-Harness: cursor\n",
			"X-Agent-Harness: claude\n",
			"X-Agent-Harness: claude-code\n",
			"X-Agent-Harness: aider\n",
			"X-Agent-Harness: zed\n",
			"X-Agent-Harness: pi@1.0.0\n",
		} {
			vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
				Hash:       "human-co",
				AuthorName: "Ada Lovelace",
				Body:       bodyPrefix + "Co-authored-by: " + co + "\nSigned-off-by: " + co + "\n",
			}, provenance.CheckPolicy{})
			if len(vs) != 0 {
				t.Errorf("human co-author %q (prefix=%q) falsely flagged: %+v", co, bodyPrefix, vs)
			}
		}
	}

	aiCoAuthors := []string{
		"Devin <devin@devin.ai>",
		"Devin <bot@cognition.ai>",
		"Devin",
		"Devin Bot <bot@example.com>",
		"devin-bot <bot@example.com>",
		"Cursor <cursoragent@cursor.com>",
		"Cursor <noreply@cursor.sh>",
		"Cursor Bot <bot@cursor.sh>",
		"<bot@cursor.sh>",
		"bot@cursor.sh",
		"Cursor",
		"Cursor AI <ai@example.com>",
		"cursor-agent <agent@example.com>",
		"Gemini",
		"gemini-2.5-pro <bot@example.com>",
		"Gemini CLI <gemini@google.com>",
		"Google Gemini <noreply@google.com>",
		"aider",
		"Aider Bot <bot@example.com>",
		"aider-bot <bot@example.com>",
		"Claude Bot <bot@example.com>",
		"Claude Sonnet <noreply@example.com>",
	}
	for _, co := range aiCoAuthors {
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "ai-co",
			Body: "Co-authored-by: " + co + "\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vs, provenance.RuleAICoAuthoredBy) {
			t.Errorf("AI co-author %q was not flagged: %+v", co, vs)
		}

		vsSigned := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "ai-so",
			Body: "Signed-off-by: " + co + "\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vsSigned, provenance.RuleAISignedOffBy) {
			t.Errorf("AI signed-off-by %q was not flagged: %+v", co, vsSigned)
		}
	}
}

func TestCheckCommitCompliance_SlashAndQuotedCoAuthors(t *testing.T) {
	t.Parallel()

	bad := []string{
		`anthropic/claude-sonnet-5.5 <ai@example.com>`,
		`"anthropic/claude-sonnet-5.5" <ai@example.com>`,
		`openai/gpt-6-astra <ai@example.com>`,
		`google/gemini-4-carbon <ai@example.com>`,
		`openrouter/anthropic/claude-sonnet-5.5 <ai@example.com>`,
		`myorg/claude-sonnet-5.5 <ai@example.com>`,
		`"Claude" <ai@example.com>`,
		`'Claude' <ai@example.com>`,
		`"Claude Code" <ai@example.com>`,
		`"Devin" <ai@example.com>`,
		`Claude (AI) <ai@example.com>`,
		`"Claude" (Agent) <ai@example.com>`,
		`Claude [AI] <ai@example.com>`,
		`ChatGPT <ai@example.com>`,
		`Gemini 2.5 Pro <ai@example.com>`,
		`Gemini 2.0 Flash <ai@example.com>`,
		`Gemini Ultra <ai@example.com>`,
		`Gemini Nano <ai@example.com>`,
		`GPT 4o <ai@example.com>`,
		`GPT 4 <ai@example.com>`,
		`GPT 5 <ai@example.com>`,
		`GPT4o <ai@example.com>`,
	}
	for _, co := range bad {
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "bad-co",
			Body: "Co-authored-by: " + co + "\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vs, provenance.RuleAICoAuthoredBy) {
			t.Errorf("Co-authored-by %q was not flagged: %+v", co, vs)
		}

		vsSO := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash: "bad-so",
			Body: "Signed-off-by: " + co + "\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vsSO, provenance.RuleAISignedOffBy) {
			t.Errorf("Signed-off-by %q was not flagged: %+v", co, vsSO)
		}
	}

	allowed := []string{
		`"Jean-Claude" <jc@example.com>`,
		`'Jean-Claude' <jc@example.com>`,
		`"Claude Monet" <cmonet@example.com>`,
		`Alice/Bob <ab@example.com>`,
		`"Devin Brooks" <dbrooks@example.com>`,
		`"Gemini Patel" <gpatel@example.com>`,
	}
	for _, co := range allowed {
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash:       "ok-co",
			AuthorName: "Ada Lovelace",
			Body:       "Co-authored-by: " + co + "\nSigned-off-by: " + co + "\n",
		}, provenance.CheckPolicy{})
		if len(vs) != 0 {
			t.Errorf("human identity %q falsely flagged: %+v", co, vs)
		}
	}
}

func TestCheckCommitCompliance_HarnessOnly(t *testing.T) {
	t.Parallel()

	t.Run("valid harness-only round-trip with and without tools and aliases", func(t *testing.T) {
		metas := []provenance.Metadata{
			{Harness: "cursor"},
			{Harness: "cursor@0.50.0", Tools: []string{"go-test"}},
			{Harness: "agy@2.0.0", Tools: []string{"golangci-lint", "go-test"}},
			{Harness: "custom-ide@1.2.3"},
		}
		for _, meta := range metas {
			var body string
			for _, tr := range meta.Trailers() {
				body += tr.String() + "\n"
			}
			vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
				Hash:       "ho-ok",
				AuthorName: meta.FormatAuthorName("Alice"),
				Body:       body,
			}, provenance.CheckPolicy{
				RequireProvenance:   true,
				RequireTrailersOnAI: true,
				RequireHarness:      true,
			})
			if len(vs) != 0 {
				t.Errorf("meta=%+v round-trip violations = %+v\nbody:\n%s", meta, vs, body)
			}
		}
	})

	t.Run("valid standalone Assisted-by known harness without X-Agent-Harness", func(t *testing.T) {
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash:       "ho-standalone",
			AuthorName: "Alice by cursor",
			Body:       "Assisted-by: cursor\n",
		}, provenance.CheckPolicy{
			RequireProvenance:   true,
			RequireTrailersOnAI: true,
			RequireHarness:      true,
			AllowedHarnesses:    []string{"cursor"},
			AllowedProviders:    []string{"anthropic"},
		})
		if len(vs) != 0 {
			t.Fatalf("expected 0 violations, got %+v", vs)
		}
	})

	t.Run("author harness mismatch triggers RuleAuthorModelMismatch", func(t *testing.T) {
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash:       "ho-author-mismatch",
			AuthorName: "Alice by windsurf",
			Body:       "Assisted-by: cursor\nX-Agent-Harness: cursor\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vs, provenance.RuleAuthorModelMismatch) {
			t.Errorf("expected %s, got %+v", provenance.RuleAuthorModelMismatch, vs)
		}
	})

	t.Run("harness mismatch between Assisted-by and X-Agent-Harness", func(t *testing.T) {
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash:       "ho-harness-mismatch",
			AuthorName: "Alice by cursor",
			Body:       "Assisted-by: cursor\nX-Agent-Harness: windsurf\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vs, provenance.RuleHarnessMismatch) {
			t.Errorf("expected %s, got %+v", provenance.RuleHarnessMismatch, vs)
		}
	})

	t.Run("malformed trailing colon Assisted-by still triggers RuleInvalidModelID", func(t *testing.T) {
		vs := provenance.CheckCommitCompliance(provenance.CommitCheckInput{
			Hash:       "ho-trailing-colon",
			AuthorName: "Alice",
			Body:       "Assisted-by: cursor:\nX-Agent-Harness: cursor\n",
		}, provenance.CheckPolicy{})
		if !hasViolationRule(vs, provenance.RuleInvalidModelID) {
			t.Errorf("expected %s for trailing-colon Assisted-by, got %+v", provenance.RuleInvalidModelID, vs)
		}
	})
}
