package store

import (
	"strings"
	"unicode/utf8"
)

// ftsEligible reports whether text can be answered by the trigram FTS index.
// The trigram tokenizer only indexes sequences of three or more characters, so
// a query with any shorter whitespace-separated term would silently match
// nothing (or match rows that only contain the long terms). Such queries must
// fall back to LIKE instead.
func ftsEligible(text string) bool {
	terms := strings.Fields(text)
	if len(terms) == 0 {
		return false
	}
	for _, term := range terms {
		if utf8.RuneCountInString(term) < 3 {
			return false
		}
	}
	return true
}
