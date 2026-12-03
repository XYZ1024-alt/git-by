package provenance_test

import (
	"reflect"
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

func TestParseTrailers(t *testing.T) {
	t.Parallel()

	t.Run("empty and whitespace only", func(t *testing.T) {
		for _, in := range []string{"", "   ", "\r\n\t\n"} {
			if got := provenance.ParseTrailers(in); len(got) != 0 {
				t.Errorf("ParseTrailers(%q) = %+v, want nil/empty", in, got)
			}
		}
	})

	t.Run("trailers-only commit body parses line 0 (%b compatibility)", func(t *testing.T) {
		body := "Assisted-by: pi:gpt-6-astra [go-test]\nX-Agent-Implementer: openai/gpt-6-astra\nX-Agent-Harness: pi@1.0.0\n"
		got := provenance.ParseTrailers(body)
		want := []provenance.Trailer{
			{Key: "Assisted-by", Value: "pi:gpt-6-astra [go-test]"},
			{Key: "X-Agent-Implementer", Value: "openai/gpt-6-astra"},
			{Key: "X-Agent-Harness", Value: "pi@1.0.0"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("CRLF and stray CR with trailing blank lines", func(t *testing.T) {
		body := "Body paragraph.\r\n\r\nAssisted-by: pi:o3\r\nX-Agent-Planner: openai/o3\r\r\n  \n"
		got := provenance.ParseTrailers(body)
		want := []provenance.Trailer{
			{Key: "Assisted-by", Value: "pi:o3"},
			{Key: "X-Agent-Planner", Value: "openai/o3"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("ignores earlier paragraph trailers and indented prose examples", func(t *testing.T) {
		body := "Example trailer format:\n  Assisted-by: fake-indented-model\n\nImplemented manually."
		if got := provenance.ParseTrailers(body); len(got) != 0 {
			t.Fatalf("expected nil for prose body with indented example, got %+v", got)
		}

		onlyIndented := "  Assisted-by: fake"
		if got := provenance.ParseTrailers(onlyIndented); len(got) != 0 {
			t.Fatalf("expected nil for indented-only body, got %+v", got)
		}

		earlierParagraph := "Assisted-by: stale-in-prose\n\nNormal closing paragraph."
		if got := provenance.ParseTrailers(earlierParagraph); len(got) != 0 {
			t.Fatalf("expected nil when final paragraph is prose, got %+v", got)
		}
	})

	t.Run("cherry-picked line and RFC-822 folded continuations", func(t *testing.T) {
		body := "Summary body\n\n" +
			"X-Agent-Implementer: openai/gpt-6-astra,\n" +
			"  anthropic/claude-sonnet-4\n" +
			"(cherry picked from commit 1234567890abcdef)\n" +
			"Signed-off-by: Ada Lovelace <ada@example.com>\n"
		got := provenance.ParseTrailers(body)
		want := []provenance.Trailer{
			{Key: "X-Agent-Implementer", Value: "openai/gpt-6-astra, anthropic/claude-sonnet-4"},
			{Key: "Signed-off-by", Value: "Ada Lovelace <ada@example.com>"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("preserves empty trailer values for compliance checking", func(t *testing.T) {
		body := "Assisted-by: \nX-Agent-Planner:\n"
		got := provenance.ParseTrailers(body)
		want := []provenance.Trailer{
			{Key: "Assisted-by", Value: ""},
			{Key: "X-Agent-Planner", Value: ""},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
}

func TestParseCommitAttribution(t *testing.T) {
	t.Parallel()

	t.Run("full multi-role relay with tools", func(t *testing.T) {
		body := "Assisted-by: pi:gpt-6-astra [golangci-lint, go-test] [go-test] [rg]\n" +
			"X-Agent-Orchestrator: anthropic/claude-opus-4\n" +
			"X-Agent-Planner: openai/o3\n" +
			"X-Agent-Implementer: openai/gpt-6-astra, anthropic/claude-sonnet-4\n" +
			"X-Agent-Reviewer: google/gemini-2.5-pro\n" +
			"X-Agent-Committer: anthropic/claude-haiku-4\n" +
			"X-Agent-Harness: pi@1.0.0\n"

		attr := provenance.ParseCommitAttribution("Shelby Miller by gpt-6-astra & 1 more", body)
		if !attr.IsAI {
			t.Fatal("expected IsAI=true")
		}
		if attr.AuthorBaseName != "Shelby Miller" {
			t.Errorf("AuthorBaseName = %q, want Shelby Miller", attr.AuthorBaseName)
		}
		if attr.AuthorModel != "gpt-6-astra" || attr.AuthorMultiMore != 1 {
			t.Errorf("AuthorModel=%q AuthorMultiMore=%d, want gpt-6-astra, 1", attr.AuthorModel, attr.AuthorMultiMore)
		}
		if attr.PrimaryModel != "openai/gpt-6-astra" {
			t.Errorf("PrimaryModel = %q, want openai/gpt-6-astra", attr.PrimaryModel)
		}
		if attr.Metadata.Harness != "pi@1.0.0" {
			t.Errorf("Metadata.Harness = %q, want pi@1.0.0", attr.Metadata.Harness)
		}
		wantTools := []string{"golangci-lint", "go-test", "rg"}
		if !reflect.DeepEqual(attr.Metadata.Tools, wantTools) {
			t.Errorf("Metadata.Tools = %v, want %v", attr.Metadata.Tools, wantTools)
		}
		if len(attr.AssistedBy) != 1 || attr.AssistedBy[0].Harness != "pi" || attr.AssistedBy[0].Model != "gpt-6-astra" {
			t.Errorf("AssistedBy = %+v", attr.AssistedBy)
		}
		if !reflect.DeepEqual(attr.AssistedBy[0].Tools, wantTools) {
			t.Errorf("AssistedBy[0].Tools = %v, want %v", attr.AssistedBy[0].Tools, wantTools)
		}
	})

	t.Run("scoped npm harness in Assisted-by", func(t *testing.T) {
		body := "Assisted-by: @anthropic-ai/claude-code:o3 [go-test]\nX-Agent-Harness: @anthropic-ai/claude-code@1.2.3\n"
		attr := provenance.ParseCommitAttribution("Ada", body)
		if len(attr.AssistedBy) != 1 {
			t.Fatalf("AssistedBy len = %d, want 1", len(attr.AssistedBy))
		}
		if attr.AssistedBy[0].Harness != "@anthropic-ai/claude-code" {
			t.Errorf("Harness = %q, want @anthropic-ai/claude-code", attr.AssistedBy[0].Harness)
		}
		if attr.AssistedBy[0].Model != "o3" {
			t.Errorf("Model = %q, want o3", attr.AssistedBy[0].Model)
		}
		if !reflect.DeepEqual(attr.Metadata.Implementers, []string{"o3"}) {
			t.Errorf("Implementers = %v, want [o3]", attr.Metadata.Implementers)
		}
	})

	t.Run("kernel-style Assisted-by-only keeps Metadata.Harness empty", func(t *testing.T) {
		body := "Assisted-by: cursor:anthropic/claude-sonnet-4 [rg] [go-test]\n"
		attr := provenance.ParseCommitAttribution("Shelby Miller", body)
		if !attr.IsAI {
			t.Fatal("expected IsAI=true")
		}
		if attr.Metadata.Harness != "" {
			t.Errorf("Metadata.Harness = %q, want empty", attr.Metadata.Harness)
		}
		if len(attr.AssistedBy) != 1 || attr.AssistedBy[0].Harness != "cursor" || attr.AssistedBy[0].Model != "anthropic/claude-sonnet-4" {
			t.Errorf("AssistedBy = %+v", attr.AssistedBy)
		}
		if !reflect.DeepEqual(attr.Metadata.Implementers, []string{"anthropic/claude-sonnet-4"}) {
			t.Errorf("Implementers = %v", attr.Metadata.Implementers)
		}
		if !reflect.DeepEqual(attr.Metadata.Tools, []string{"rg", "go-test"}) {
			t.Errorf("Tools = %v", attr.Metadata.Tools)
		}
	})

	t.Run("kernel-style display name with email", func(t *testing.T) {
		body := "Assisted-by: Claude Sonnet <claude@anthropic.com>\n"
		attr := provenance.ParseCommitAttribution("Ada", body)
		if len(attr.AssistedBy) != 1 || attr.AssistedBy[0].Model != "Claude Sonnet" {
			t.Errorf("AssistedBy = %+v, want Model='Claude Sonnet'", attr.AssistedBy)
		}
	})

	t.Run("planner-only commit does not pollute Implementers", func(t *testing.T) {
		body := "Assisted-by: pi:o3\nX-Agent-Planner: openai/o3\nX-Agent-Harness: pi@1.0.0\n"
		attr := provenance.ParseCommitAttribution("Ada by o3", body)
		if len(attr.Metadata.Implementers) != 0 {
			t.Errorf("Implementers = %v, want nil", attr.Metadata.Implementers)
		}
		if attr.PrimaryModel != "openai/o3" {
			t.Errorf("PrimaryModel = %q, want openai/o3", attr.PrimaryModel)
		}
	})

	t.Run("reviewer-only commit", func(t *testing.T) {
		body := "X-Agent-Reviewer: openai/o3\n"
		attr := provenance.ParseCommitAttribution("Ada", body)
		if !attr.IsAI {
			t.Fatal("expected IsAI=true")
		}
		if attr.PrimaryModel != "" {
			t.Errorf("PrimaryModel = %q, want empty", attr.PrimaryModel)
		}
	})

	t.Run("author-only formats including legacy +N without polluting Implementers", func(t *testing.T) {
		cases := []struct {
			author    string
			wantBase  string
			wantModel string
			wantMore  int
		}{
			{"Alice Wonderland by deepseek-r1", "Alice Wonderland", "deepseek-r1", 0},
			{"by claude-sonnet-4", "", "claude-sonnet-4", 0},
			{"Ada by gpt-6-astra & 2 more", "Ada", "gpt-6-astra", 2},
			{"Ada by gpt-6+1", "Ada", "gpt-6", 1},
		}
		for _, tc := range cases {
			attr := provenance.ParseCommitAttribution(tc.author, "")
			if !attr.IsAI {
				t.Errorf("%q: expected IsAI=true", tc.author)
			}
			if attr.AuthorBaseName != tc.wantBase || attr.AuthorModel != tc.wantModel || attr.AuthorMultiMore != tc.wantMore {
				t.Errorf("%q: got base=%q model=%q more=%d, want base=%q model=%q more=%d",
					tc.author, attr.AuthorBaseName, attr.AuthorModel, attr.AuthorMultiMore, tc.wantBase, tc.wantModel, tc.wantMore)
			}
			if len(attr.Metadata.Implementers) != 0 {
				t.Errorf("%q: Implementers should remain nil, got %v", tc.author, attr.Metadata.Implementers)
			}
			if attr.PrimaryModel != tc.wantModel {
				t.Errorf("%q: PrimaryModel=%q, want %q", tc.author, attr.PrimaryModel, tc.wantModel)
			}
		}
	})

	t.Run("pure human commit with human trailers", func(t *testing.T) {
		body := "Signed-off-by: Shelby Miller <shelby@example.com>\nCo-authored-by: Jean-Claude <jc@example.com>\n"
		attr := provenance.ParseCommitAttribution("Shelby Miller", body)
		if attr.IsAI {
			t.Fatal("expected IsAI=false for pure human commit")
		}
		if attr.AuthorBaseName != "Shelby Miller" {
			t.Errorf("AuthorBaseName = %q", attr.AuthorBaseName)
		}
		if !reflect.DeepEqual(attr.SignedOffBy, []string{"Shelby Miller <shelby@example.com>"}) {
			t.Errorf("SignedOffBy = %v", attr.SignedOffBy)
		}
		if !reflect.DeepEqual(attr.CoAuthoredBy, []string{"Jean-Claude <jc@example.com>"}) {
			t.Errorf("CoAuthoredBy = %v", attr.CoAuthoredBy)
		}
	})
}

func TestParseTrailers_URLsAndMixedProseParity(t *testing.T) {
	t.Parallel()

	nilCases := []struct {
		name string
		body string
	}{
		{"prose without blank line before trailer", "Some prose without blank line\nAssisted-by: claude-sonnet-4\n"},
		{"bare https URL paragraph", "Fix bug.\n\nhttps://example.com/foo\n"},
		{"bare http URL paragraph", "Fix bug.\n\nhttp://example.com/foo\n"},
		{"trailer followed by bare URL without blank line", "Fix bug.\n\nAssisted-by: claude-sonnet-4\nhttps://example.com/foo\n"},
		{"non-trailer line inside final paragraph", "Fix bug.\n\nNot a trailer\nAssisted-by: claude-sonnet-4\n"},
		{"orphaned indented line before trailer", "Fix bug.\n\n  indented\nAssisted-by: claude-sonnet-4\n"},
	}
	for _, tc := range nilCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := provenance.ParseTrailers(tc.body); len(got) != 0 {
				t.Fatalf("ParseTrailers(%q) = %+v, want nil", tc.body, got)
			}
		})
	}

	validCases := []struct {
		name string
		body string
		want []provenance.Trailer
	}{
		{
			name: "standalone trailer line",
			body: "Assisted-by: claude-sonnet-4\n",
			want: []provenance.Trailer{{Key: "Assisted-by", Value: "claude-sonnet-4"}},
		},
		{
			name: "trailer after blank line without space after colon",
			body: "Fix.\n\nAssisted-by:claude-sonnet-4\n",
			want: []provenance.Trailer{{Key: "Assisted-by", Value: "claude-sonnet-4"}},
		},
		{
			name: "trailer value containing URL",
			body: "Fix.\n\nAssisted-by: https://example.com/model\n",
			want: []provenance.Trailer{{Key: "Assisted-by", Value: "https://example.com/model"}},
		},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			got := provenance.ParseTrailers(tc.body)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseTrailers(%q) = %+v, want %+v", tc.body, got, tc.want)
			}
		})
	}
}

func TestParseCommitAttribution_ColonTaggedModels(t *testing.T) {
	t.Parallel()

	t.Run("colon-tagged models without X-Agent-* keep Harness empty", func(t *testing.T) {
		models := []string{
			"llama3:8b",
			"anthropic.claude-3-5-sonnet-20241022-v2:0",
			"claude-3.5-sonnet:free",
			"qwen2.5:70b",
			"mixtral:1.5",
			"gemma:latest",
			"model:beta",
			"model:alpha",
			"model:preview",
			"model:instruct",
			"model:chat",
		}
		for _, m := range models {
			attr := provenance.ParseCommitAttribution("Ada", "Assisted-by: "+m+"\n")
			if len(attr.AssistedBy) != 1 {
				t.Fatalf("%q: AssistedBy len = %d, want 1", m, len(attr.AssistedBy))
			}
			if attr.AssistedBy[0].Harness != "" {
				t.Errorf("%q: Harness = %q, want empty", m, attr.AssistedBy[0].Harness)
			}
			if attr.AssistedBy[0].Model != m {
				t.Errorf("%q: Model = %q, want %q", m, attr.AssistedBy[0].Model, m)
			}
		}
	})

	t.Run("preserves real harnesses with colon-tagged and regular models", func(t *testing.T) {
		cases := []struct {
			raw         string
			wantHarness string
			wantModel   string
		}{
			{"pi:o3", "pi", "o3"},
			{"cursor:claude-sonnet-4", "cursor", "claude-sonnet-4"},
			{"customharness:claude-sonnet-4", "customharness", "claude-sonnet-4"},
			{"pi:llama3:8b", "pi", "llama3:8b"},
			{"customharness:llama3:8b", "customharness", "llama3:8b"},
		}
		for _, tc := range cases {
			attr := provenance.ParseCommitAttribution("Ada", "Assisted-by: "+tc.raw+"\n")
			if len(attr.AssistedBy) != 1 {
				t.Fatalf("%q: AssistedBy len = %d, want 1", tc.raw, len(attr.AssistedBy))
			}
			if attr.AssistedBy[0].Harness != tc.wantHarness || attr.AssistedBy[0].Model != tc.wantModel {
				t.Errorf("%q: got (%q, %q), want (%q, %q)", tc.raw, attr.AssistedBy[0].Harness, attr.AssistedBy[0].Model, tc.wantHarness, tc.wantModel)
			}
		}
	})

	t.Run("X-Agent-* fallback resolves arbitrary colon-tagged model when Harness is empty", func(t *testing.T) {
		bodyImpl := "Assisted-by: custom-model:custom-tag [go-test]\nX-Agent-Implementer: myprovider/custom-model:custom-tag\n"
		attr := provenance.ParseCommitAttribution("Ada", bodyImpl)
		if len(attr.AssistedBy) != 1 || attr.AssistedBy[0].Harness != "" || attr.AssistedBy[0].Model != "custom-model:custom-tag" {
			t.Errorf("AssistedBy = %+v, want Harness='' Model='custom-model:custom-tag'", attr.AssistedBy)
		}

		bodyPlan := "Assisted-by: custom-model:custom-tag\nX-Agent-Planner: myprovider/custom-model:custom-tag\n"
		attrPlan := provenance.ParseCommitAttribution("Ada", bodyPlan)
		if len(attrPlan.AssistedBy) != 1 || attrPlan.AssistedBy[0].Harness != "" || attrPlan.AssistedBy[0].Model != "custom-model:custom-tag" {
			t.Errorf("Planner AssistedBy = %+v", attrPlan.AssistedBy)
		}
		if len(attrPlan.Metadata.Implementers) != 0 {
			t.Errorf("Planner-only commit polluted Implementers: %v", attrPlan.Metadata.Implementers)
		}
	})

	t.Run("X-Agent-Harness reconciles unlisted harness with digit-prefixed or tag-word models", func(t *testing.T) {
		cases := []struct {
			name        string
			body        string
			wantHarness string
			wantModel   string
			wantImpls   []string
		}{
			{
				name:        "customharness with digit-prefixed model and explicit implementer",
				body:        "Assisted-by: customharness:7b-instruct\nX-Agent-Implementer: mistral/7b-instruct\nX-Agent-Harness: customharness\n",
				wantHarness: "customharness",
				wantModel:   "7b-instruct",
				wantImpls:   []string{"mistral/7b-instruct"},
			},
			{
				name:        "customharness with digit-prefixed model and tools",
				body:        "Assisted-by: customharness:7b-instruct [go-test]\nX-Agent-Implementer: mistral/7b-instruct\nX-Agent-Harness: customharness\n",
				wantHarness: "customharness",
				wantModel:   "7b-instruct",
				wantImpls:   []string{"mistral/7b-instruct"},
			},
			{
				name:        "devin with digit-prefixed model and explicit implementer",
				body:        "Assisted-by: devin:7b-instruct\nX-Agent-Implementer: mistral/7b-instruct\nX-Agent-Harness: devin\n",
				wantHarness: "devin",
				wantModel:   "7b-instruct",
				wantImpls:   []string{"mistral/7b-instruct"},
			},
			{
				name:        "my-agent with tag-word model and explicit implementer",
				body:        "Assisted-by: my-agent:chat\nX-Agent-Implementer: custom/chat\nX-Agent-Harness: my-agent\n",
				wantHarness: "my-agent",
				wantModel:   "chat",
				wantImpls:   []string{"custom/chat"},
			},
			{
				name:        "uppercase versioned harness reconciles lowercase Assisted-by prefix",
				body:        "Assisted-by: customharness:7b-instruct\nX-Agent-Implementer: mistral/7b-instruct\nX-Agent-Harness: CustomHarness@1.0\n",
				wantHarness: "customharness",
				wantModel:   "7b-instruct",
				wantImpls:   []string{"mistral/7b-instruct"},
			},
			{
				name:        "my-agent with versioned harness and digit-prefixed model without explicit implementer",
				body:        "Assisted-by: my-agent:3.1-70b\nX-Agent-Harness: my-agent@2.0\n",
				wantHarness: "my-agent",
				wantModel:   "3.1-70b",
				wantImpls:   []string{"3.1-70b"},
			},
			{
				name:        "my-agent with tag-word model without explicit implementer",
				body:        "Assisted-by: my-agent:chat\nX-Agent-Harness: my-agent\n",
				wantHarness: "my-agent",
				wantModel:   "chat",
				wantImpls:   []string{"chat"},
			},
			{
				name:        "planner-only custom harness does not pollute Implementers after reconciliation",
				body:        "Assisted-by: customharness:7b-instruct\nX-Agent-Planner: mistral/7b-instruct\nX-Agent-Harness: customharness\n",
				wantHarness: "customharness",
				wantModel:   "7b-instruct",
				wantImpls:   nil,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				attr := provenance.ParseCommitAttribution("Ada", tc.body)
				if len(attr.AssistedBy) != 1 {
					t.Fatalf("AssistedBy len = %d, want 1", len(attr.AssistedBy))
				}
				if attr.AssistedBy[0].Harness != tc.wantHarness || attr.AssistedBy[0].Model != tc.wantModel {
					t.Errorf("AssistedBy[0] = (%q, %q), want (%q, %q)",
						attr.AssistedBy[0].Harness, attr.AssistedBy[0].Model, tc.wantHarness, tc.wantModel)
				}
				if !reflect.DeepEqual(attr.Metadata.Implementers, tc.wantImpls) {
					t.Errorf("Metadata.Implementers = %v, want %v", attr.Metadata.Implementers, tc.wantImpls)
				}
			})
		}
	})
}

func TestParseCommitAttribution_NestedAndUnclosedBrackets(t *testing.T) {
	t.Parallel()

	t.Run("nested brackets preserve balanced tool without stray closing bracket", func(t *testing.T) {
		attr := provenance.ParseCommitAttribution("Ada", "Assisted-by: claude-code:claude-sonnet-4 [tool [v1]]\n")
		if len(attr.AssistedBy) != 1 {
			t.Fatalf("AssistedBy len = %d, want 1", len(attr.AssistedBy))
		}
		if attr.AssistedBy[0].Harness != "claude-code" || attr.AssistedBy[0].Model != "claude-sonnet-4" {
			t.Errorf("got (%q, %q), want (claude-code, claude-sonnet-4)", attr.AssistedBy[0].Harness, attr.AssistedBy[0].Model)
		}
		if !reflect.DeepEqual(attr.AssistedBy[0].Tools, []string{"tool [v1]"}) {
			t.Errorf("Tools = %v, want [tool [v1]]", attr.AssistedBy[0].Tools)
		}
	})

	t.Run("nested brackets with inner comma", func(t *testing.T) {
		attr := provenance.ParseCommitAttribution("Ada", "Assisted-by: claude-code:claude-sonnet-4 [tool [a, b], other]\n")
		if attr.AssistedBy[0].Model != "claude-sonnet-4" {
			t.Errorf("Model = %q, want claude-sonnet-4", attr.AssistedBy[0].Model)
		}
		if !reflect.DeepEqual(attr.AssistedBy[0].Tools, []string{"tool [a, b]", "other"}) {
			t.Errorf("Tools = %v, want [tool [a, b] other]", attr.AssistedBy[0].Tools)
		}
	})

	t.Run("unclosed bracket strips trailing suffix cleanly", func(t *testing.T) {
		attr := provenance.ParseCommitAttribution("Ada", "Assisted-by: claude-code:claude-sonnet-4 [unclosed\n")
		if len(attr.AssistedBy) != 1 {
			t.Fatalf("AssistedBy len = %d, want 1", len(attr.AssistedBy))
		}
		if attr.AssistedBy[0].Harness != "claude-code" || attr.AssistedBy[0].Model != "claude-sonnet-4" {
			t.Errorf("got (%q, %q), want (claude-code, claude-sonnet-4)", attr.AssistedBy[0].Harness, attr.AssistedBy[0].Model)
		}
		if len(attr.AssistedBy[0].Tools) != 0 {
			t.Errorf("Tools = %v, want empty", attr.AssistedBy[0].Tools)
		}

		attrPartial := provenance.ParseCommitAttribution("Ada", "Assisted-by: claude-code:claude-sonnet-4 [go-test] [unclosed\n")
		if attrPartial.AssistedBy[0].Model != "claude-sonnet-4" {
			t.Errorf("Model = %q, want claude-sonnet-4", attrPartial.AssistedBy[0].Model)
		}
		if !reflect.DeepEqual(attrPartial.AssistedBy[0].Tools, []string{"go-test"}) {
			t.Errorf("Tools = %v, want [go-test]", attrPartial.AssistedBy[0].Tools)
		}
	})
}

func TestParseCommitAttribution_HarnessOnly(t *testing.T) {
	t.Parallel()

	t.Run("case a: Assisted-by single token matches X-Agent-Harness without role models", func(t *testing.T) {
		body := "Assisted-by: cursor [go-test]\nX-Agent-Harness: cursor\n"
		attr := provenance.ParseCommitAttribution("Alice by cursor", body)
		if !attr.IsAI {
			t.Fatal("expected IsAI=true")
		}
		if attr.AuthorBaseName != "Alice" || attr.AuthorModel != "cursor" {
			t.Errorf("AuthorBaseName=%q AuthorModel=%q, want Alice / cursor", attr.AuthorBaseName, attr.AuthorModel)
		}
		if attr.PrimaryModel != "" {
			t.Errorf("PrimaryModel = %q, want empty for harness-only commit", attr.PrimaryModel)
		}
		if len(attr.Metadata.Implementers) != 0 {
			t.Errorf("Implementers = %v, want empty", attr.Metadata.Implementers)
		}
		if attr.Metadata.Harness != "cursor" {
			t.Errorf("Metadata.Harness = %q, want cursor", attr.Metadata.Harness)
		}
		if len(attr.AssistedBy) != 1 || attr.AssistedBy[0].Harness != "cursor" || attr.AssistedBy[0].Model != "" {
			t.Errorf("AssistedBy = %+v, want Harness=cursor Model=''", attr.AssistedBy)
		}
		if !reflect.DeepEqual(attr.Metadata.Tools, []string{"go-test"}) {
			t.Errorf("Tools = %v, want [go-test]", attr.Metadata.Tools)
		}
	})

	t.Run("case a: normalized alias and custom harness with version", func(t *testing.T) {
		body := "Assisted-by: antigravity\nX-Agent-Harness: agy@2.0.0\n"
		attr := provenance.ParseCommitAttribution("Alice by antigravity", body)
		if !attr.IsAI || attr.PrimaryModel != "" || len(attr.Metadata.Implementers) != 0 {
			t.Fatalf("unexpected attribution: %+v", attr)
		}
		if len(attr.AssistedBy) != 1 || attr.AssistedBy[0].Harness != "antigravity" || attr.AssistedBy[0].Model != "" {
			t.Errorf("AssistedBy = %+v", attr.AssistedBy)
		}

		customBody := "Assisted-by: my-ide\nX-Agent-Harness: my-ide@1.0\n"
		customAttr := provenance.ParseCommitAttribution("Alice by my-ide", customBody)
		if !customAttr.IsAI || customAttr.PrimaryModel != "" || len(customAttr.Metadata.Implementers) != 0 {
			t.Fatalf("unexpected custom harness attribution: %+v", customAttr)
		}
		if len(customAttr.AssistedBy) != 1 || customAttr.AssistedBy[0].Harness != "my-ide" || customAttr.AssistedBy[0].Model != "" {
			t.Errorf("custom AssistedBy = %+v", customAttr.AssistedBy)
		}
	})

	t.Run("case b: Assisted-by known harness alone without X-Agent-* trailers", func(t *testing.T) {
		body := "Assisted-by: cursor\n"
		attr := provenance.ParseCommitAttribution("Alice by cursor", body)
		if !attr.IsAI {
			t.Fatal("expected IsAI=true")
		}
		if attr.PrimaryModel != "" {
			t.Errorf("PrimaryModel = %q, want empty", attr.PrimaryModel)
		}
		if len(attr.Metadata.Implementers) != 0 {
			t.Errorf("Implementers = %v, want empty", attr.Metadata.Implementers)
		}
		if len(attr.AssistedBy) != 1 || attr.AssistedBy[0].Harness != "cursor" || attr.AssistedBy[0].Model != "" {
			t.Errorf("AssistedBy = %+v, want Harness=cursor Model=''", attr.AssistedBy)
		}
	})

	t.Run("does not treat Assisted-by as harness-only when matching X-Agent role model exists", func(t *testing.T) {
		body := "Assisted-by: cursor\nX-Agent-Implementer: custom/cursor\nX-Agent-Harness: cursor\n"
		attr := provenance.ParseCommitAttribution("Alice by cursor", body)
		if len(attr.AssistedBy) != 1 || attr.AssistedBy[0].Model != "cursor" || attr.AssistedBy[0].Harness != "" {
			t.Errorf("AssistedBy = %+v, want Model=cursor Harness=''", attr.AssistedBy)
		}
		if !reflect.DeepEqual(attr.Metadata.Implementers, []string{"custom/cursor"}) {
			t.Errorf("Implementers = %v, want [custom/cursor]", attr.Metadata.Implementers)
		}
	})
}
