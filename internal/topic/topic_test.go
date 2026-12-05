package topic

import "testing"

func TestSuggestTopicKey(t *testing.T) {
	if got := SuggestTopicKey("architecture", "Auth Model!"); got != "architecture/auth-model" {
		t.Fatal(got)
	}
}

func TestSuggestTopicKeyFamilies(t *testing.T) {
	cases := map[string]string{
		"bugfix":       "bug",
		"architecture": "architecture",
		"decision":     "decision",
		"pattern":      "pattern",
		"config":       "config",
		"preference":   "preference",
		"policy":       "policy",
		"discovery":    "discovery",
	}
	for typ, family := range cases {
		if got := SuggestTopicKey(typ, "Some Title"); got != family+"/some-title" {
			t.Errorf("SuggestTopicKey(%q, ...) = %q, want %q", typ, got, family+"/some-title")
		}
	}
}

func TestSuggestTopicKeySlug(t *testing.T) {
	cases := []struct{ title, want string }{
		{"  Multiple   Spaces  ", "multiple-spaces"},
		{"C++ / Go?", "c-go"},
		{"already-kebab_case", "already-kebab-case"},
		{"UPPER", "upper"},
		{"v2.1 Release", "v2-1-release"},
	}
	for _, c := range cases {
		if got := SuggestTopicKey("decision", c.title); got != "decision/"+c.want {
			t.Errorf("SuggestTopicKey(decision, %q) = %q, want %q", c.title, got, "decision/"+c.want)
		}
	}
}

func TestSuggestTopicKeyEmptySlug(t *testing.T) {
	if got := SuggestTopicKey("decision", "!!!"); got != "decision" {
		t.Fatalf("SuggestTopicKey(decision, \"!!!\") = %q, want decision", got)
	}
}
