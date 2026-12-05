package store

// stateExpr computes an observation's review state from review_after. Both
// sides are normalized with datetime() so non-canonical timestamps (RFC3339
// with a 'T', timezone offsets) compare chronologically instead of as raw text.
// It is shared by every read path that reports a hit's State so they cannot
// drift apart.
const stateExpr = `CASE WHEN review_after IS NOT NULL AND datetime(review_after) <= datetime('now') THEN 'needs_review' ELSE 'active' END`
