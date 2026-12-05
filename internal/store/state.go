package store

import "fmt"

// stateExpr computes an observation's review state from review_after. Both
// sides are normalized with datetime() so non-canonical timestamps (RFC3339
// with a 'T', timezone offsets) compare chronologically instead of as raw text.
// It is shared by every read path that reports a hit's State so they cannot
// drift apart.
const stateExpr = `CASE WHEN review_after IS NOT NULL AND datetime(review_after) <= datetime('now') THEN 'needs_review' ELSE 'active' END`

// reviewMonths is how long an observation of typ stays fresh before it is due
// for review. Volatile knowledge expires sooner than durable knowledge; a type
// with no entry never expires.
func reviewMonths(typ string) int {
	switch typ {
	case "config", "preference":
		return 3
	case "discovery", "pattern", "decision":
		return 6
	case "architecture", "bugfix", "policy":
		return 12
	default:
		return 0
	}
}

// reviewAfterArg is the datetime() modifier that sets a new observation's
// review_after, or nil when the type does not expire. It is passed to SQL as
// datetime('now', ?), so a nil leaves review_after NULL.
func reviewAfterArg(typ string) any {
	if months := reviewMonths(typ); months > 0 {
		return fmt.Sprintf("+%d months", months)
	}
	return nil
}
