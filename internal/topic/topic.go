// Package topic derives stable topic keys for observations. It is a
// deterministic heuristic: no model is involved.
package topic

import (
	"strings"
	"unicode"
)

// families maps an observation type to its topic-key family.
var families = map[string]string{
	"bugfix":       "bug",
	"architecture": "architecture",
	"decision":     "decision",
	"pattern":      "pattern",
	"config":       "config",
	"preference":   "preference",
	"policy":       "policy",
	"discovery":    "discovery",
}

// SuggestTopicKey returns "<type-family>/<slug(title)>", e.g.
// "architecture/auth-model". The slug is lowercase kebab-case: every run of
// non-alphanumeric characters collapses to one "-", and leading/trailing
// separators are dropped. When the title has no alphanumerics at all, only the
// family is returned.
func SuggestTopicKey(typ, title string) string {
	family, ok := families[typ]
	if !ok {
		family = slug(typ)
	}
	if family == "" {
		family = "general"
	}
	s := slug(title)
	if s == "" {
		return family
	}
	return family + "/" + s
}

// slug lowercases text and turns every run of non-alphanumerics into a single
// "-".
func slug(text string) string {
	var b strings.Builder
	pendingDash := false
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if pendingDash && b.Len() > 0 {
				b.WriteByte('-')
			}
			pendingDash = false
			b.WriteRune(r)
			continue
		}
		pendingDash = true
	}
	return b.String()
}
