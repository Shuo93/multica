package squadpack

import (
	"sort"
	"strings"
)

// LinkTarget is the workspace row a portable token resolves to: its ID and the
// name the restored link shows.
type LinkTarget struct {
	ID   string
	Name string
}

type rewriteToken struct {
	from string
	to   string
}

// RewriteTokens turns portable @handle and $skill tokens back into the
// workspace links that name their targets, in the form the editor writes: an
// agent handle becomes "[@Name](mention://agent/ID)" and a skill name
// "[/Name](slash://skill/ID)". agents is keyed by handle and skills by the
// name the token carries. A token joined to a letter, digit, underscore or
// hyphen is left as written, so @lead is not matched inside @leader; a token
// missing from both maps is kept too.
func RewriteTokens(text string, agents map[string]LinkTarget, skills map[string]LinkTarget) string {
	mentions := rewriteTokens(agents, "@", agentLink)
	slashes := rewriteTokens(skills, "$", skillLink)

	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		var tokens []rewriteToken
		switch text[i] {
		case '@':
			tokens = mentions
		case '$':
			tokens = slashes
		default:
			out.WriteByte(text[i])
			i++
			continue
		}
		token, end := matchRewriteToken(text, i, tokens)
		if end == i {
			out.WriteByte(text[i])
			i++
			continue
		}
		out.WriteString(token.to)
		i = end
	}
	return out.String()
}

func agentLink(t LinkTarget) string {
	return "[@" + escapeMarkdownLabel(t.Name) + "](mention://agent/" + t.ID + ")"
}

func skillLink(t LinkTarget) string {
	return "[/" + escapeMarkdownLabel(t.Name) + "](slash://skill/" + t.ID + ")"
}

// rewriteTokens lists the tokens of one kind, longest first.
func rewriteTokens(targets map[string]LinkTarget, prefix string, link func(LinkTarget) string) []rewriteToken {
	tokens := make([]rewriteToken, 0, len(targets))
	for key, target := range targets {
		tokens = append(tokens, rewriteToken{from: prefix + key, to: link(target)})
	}
	sort.Slice(tokens, func(i, j int) bool { return len(tokens[i].from) > len(tokens[j].from) })
	return tokens
}

// matchRewriteToken returns the token that starts at start and the offset just
// past it. end equals start when no token matches. When the longest candidate
// that fits is joined to a name byte, the shorter candidates are tried: with
// skills named "test" and "test plan", $test is rewritten in "$test planned".
func matchRewriteToken(text string, start int, tokens []rewriteToken) (token rewriteToken, end int) {
	if start > 0 && isNameByte(text[start-1]) {
		return rewriteToken{}, start
	}
	for _, candidate := range tokens {
		end = start + len(candidate.from)
		if end > len(text) || text[start:end] != candidate.from {
			continue
		}
		if end < len(text) && isNameByte(text[end]) {
			continue
		}
		return candidate, end
	}
	return rewriteToken{}, start
}

func isNameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '-'
}

// NameSkillLinks gives every skill link whose target is in namesByID the name
// of its skill as the link label. SanitizeInstructions then writes the token
// $<skill name> for the link, which RewriteTokens resolves again when the
// package is applied. namesByID maps a skill ID to its name; text without a
// matching link is returned as it is.
func NameSkillLinks(text string, namesByID map[string]string) string {
	if text == "" || len(namesByID) == 0 {
		return text
	}
	return slashSkillRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := slashSkillRe.FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		name, ok := namesByID[parts[2]]
		if !ok {
			return match
		}
		return "[" + escapeMarkdownLabel(name) + "](slash://skill/" + parts[2] + ")"
	})
}

// SkillTokenName returns the name a skill's $token carries when the link to
// the skill has label: the label without the surrounding whitespace and a
// leading $ or /, the rule SanitizeInstructions applies to a link label.
func SkillTokenName(label string) string {
	return strings.TrimLeft(strings.TrimSpace(label), "$/")
}

// escapeMarkdownLabel escapes the characters that would end a link label or
// its target; unescapeMarkdownLabel reads them back.
func escapeMarkdownLabel(label string) string {
	return markdownLabelEscaper.Replace(label)
}

var markdownLabelEscaper = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`)
