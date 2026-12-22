package squadpack

import (
	"strings"
	"testing"
)

func TestNameSkillLinksUsesTheSkillNameAsLabel(t *testing.T) {
	names := map[string]string{"skill-1": "pr-review", "skill-2": "deploy guide"}
	const text = "Read [the checklist](slash://skill/skill-1) or [$pr-review](slash://skill/skill-1), " +
		"then [deploy](slash://skill/skill-2); keep [other](slash://skill/skill-9) and skill-1."
	want := "Read [pr-review](slash://skill/skill-1) or [pr-review](slash://skill/skill-1), " +
		"then [deploy guide](slash://skill/skill-2); keep [other](slash://skill/skill-9) and skill-1."
	if got := NameSkillLinks(text, names); got != want {
		t.Fatalf("NameSkillLinks:\n got: %q\nwant: %q", got, want)
	}
	if got := NameSkillLinks(text, nil); got != text {
		t.Fatalf("NameSkillLinks without names changed the text: %q", got)
	}
	if got := NameSkillLinks("", names); got != "" {
		t.Fatalf("NameSkillLinks of empty text: %q", got)
	}

	targets := map[string]LinkTarget{
		"pr-review":    {ID: "skill-new", Name: "pr-review"},
		"deploy guide": {ID: "skill-2-new", Name: "deploy guide-2"},
	}
	saved := SanitizeInstructions(NameSkillLinks(text, names), SanitizeContext{})
	if strings.Contains(saved, "slash://") || strings.Contains(saved, "$the checklist") {
		t.Fatalf("the saved text does not carry the skill names as tokens: %q", saved)
	}
	applied := RewriteTokens(saved, nil, targets)
	wantApplied := "Read [/pr-review](slash://skill/skill-new) or [/pr-review](slash://skill/skill-new), " +
		"then [/deploy guide-2](slash://skill/skill-2-new); keep $other and skill-1."
	if applied != wantApplied {
		t.Fatalf("links after save and apply:\n got: %q\nwant: %q", applied, wantApplied)
	}
}

func TestRewriteTokensRestoresLinks(t *testing.T) {
	agents := map[string]LinkTarget{
		"reviewer": {ID: "agent-reviewer", Name: "审阅官"},
		"lead":     {ID: "agent-lead", Name: "Lead"},
	}
	skills := map[string]LinkTarget{
		"pr-review": {ID: "skill-pr", Name: "pr-review-2"},
		"test plan": {ID: "skill-plan", Name: "test plan"},
	}
	input := "Escalate to @reviewer, then @lead.\nFollow `$pr-review` and $test plan today.\n" +
		"Unchanged: @stranger @lead-2 x@lead @reviewer1 @member $pr-reviews $unknown."
	want := "Escalate to [@审阅官](mention://agent/agent-reviewer), then [@Lead](mention://agent/agent-lead).\n" +
		"Follow `[/pr-review-2](slash://skill/skill-pr)` and [/test plan](slash://skill/skill-plan) today.\n" +
		"Unchanged: @stranger @lead-2 x@lead @reviewer1 @member $pr-reviews $unknown."
	if got := RewriteTokens(input, agents, skills); got != want {
		t.Fatalf("RewriteTokens:\n got: %q\nwant: %q", got, want)
	}
}

func TestSkillTokenNameIsTheTokenOfALinkWithThatLabel(t *testing.T) {
	for _, label := range []string{"pr-review", "/pr-review", "$deploy", "/$deploy", "review ", "/ review", " $both ", "$/"} {
		saved := SanitizeInstructions("["+label+"](slash://skill/skill-1)", SanitizeContext{})
		if token := SkillTokenName(label); token != "" && saved != "$"+token {
			t.Fatalf("a link with the label %q is saved as %q, want %q", label, saved, "$"+token)
		}
	}
}

func TestRewriteTokensTriesTheShorterTokenAtANameBoundary(t *testing.T) {
	skills := map[string]LinkTarget{
		"test":      {ID: "skill-test", Name: "test"},
		"test plan": {ID: "skill-plan", Name: "test plan"},
	}
	input := "$test planned; $test plan; $test."
	want := "[/test](slash://skill/skill-test) planned; [/test plan](slash://skill/skill-plan); [/test](slash://skill/skill-test)."
	if got := RewriteTokens(input, nil, skills); got != want {
		t.Fatalf("RewriteTokens:\n got: %q\nwant: %q", got, want)
	}
}

func TestRewriteTokensEscapesLinkLabels(t *testing.T) {
	agents := map[string]LinkTarget{
		"bot":  {ID: "agent-new", Name: "Bot [TF] (dev)"},
		"path": {ID: "agent-2", Name: `C:\build`},
	}
	skills := map[string]LinkTarget{"deploy (prod)": {ID: "skill-new", Name: "deploy (prod)"}}
	applied := RewriteTokens("@bot uses $deploy (prod) and @path.", agents, skills)
	want := `[@Bot \[TF\] \(dev\)](mention://agent/agent-new) uses [/deploy \(prod\)](slash://skill/skill-new) and ` +
		`[@C:\\build](mention://agent/agent-2).`
	if applied != want {
		t.Fatalf("links of names with brackets, parentheses and backslashes:\n got: %q\nwant: %q", applied, want)
	}

	handles := map[string]string{"agent-new": "bot", "agent-2": "path"}
	if saved := SanitizeInstructions(applied, SanitizeContext{AgentHandles: handles}); saved != "@bot uses $deploy (prod) and @path." {
		t.Fatalf("the applied links do not return to tokens when they are saved again: %q", saved)
	}
}

func TestRewriteTokensPrefersTheLongestToken(t *testing.T) {
	agents := map[string]LinkTarget{
		"lead":   {ID: "a1", Name: "Lead"},
		"lead-2": {ID: "a2", Name: "Lead 2"},
	}
	want := "[@Lead](mention://agent/a1) [@Lead 2](mention://agent/a2)"
	if got := RewriteTokens("@lead @lead-2", agents, nil); got != want {
		t.Fatalf("RewriteTokens: got %q, want %q", got, want)
	}
}

func TestRewriteTokensMatchesAtTextEdges(t *testing.T) {
	agents := map[string]LinkTarget{"lead": {ID: "a1", Name: "Lead"}}
	link := "[@Lead](mention://agent/a1)"
	if got := RewriteTokens("@lead @lead\n@lead", agents, nil); got != link+" "+link+"\n"+link {
		t.Fatalf("tokens at text edges: %q", got)
	}
	if got := RewriteTokens("找@lead。", agents, nil); got != "找"+link+"。" {
		t.Fatalf("token beside non-ASCII text: %q", got)
	}
}

func TestRewriteTokensKeepsTextWithoutTargets(t *testing.T) {
	const text = "Keep @reviewer and $pr-review."
	if got := RewriteTokens(text, nil, nil); got != text {
		t.Fatalf("RewriteTokens with no targets changed the text: %q", got)
	}
	if got := RewriteTokens("", map[string]LinkTarget{"a": {ID: "1", Name: "A"}}, nil); got != "" {
		t.Fatalf("RewriteTokens of empty text: %q", got)
	}
}
