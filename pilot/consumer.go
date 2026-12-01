package pilot

import (
	"context"
	"fmt"
	"slices"
)

type ConsumerOutput struct {
	ItemIDs          []string `json:"itemIDs"`
	RequestedCursors []string `json:"requestedCursors"`
}

// Collect models the three pilot revisions. The original Storefront treats
// an empty page as terminal. Export and the repaired Storefront follow nextCursor.
func Collect(ctx context.Context, endpoint, revision string) (*ConsumerOutput, error) {
	switch revision {
	case "storefront-original", "catalog-export", "storefront-corrected":
	default:
		return nil, fmt.Errorf("unknown catalog consumer %q", revision)
	}
	result := &ConsumerOutput{ItemIDs: []string{}}
	err := walkPages(ctx, endpoint, nil, func(exchange Exchange, p page) bool {
		result.RequestedCursors = append(result.RequestedCursors, exchange.Cursor)
		result.ItemIDs = append(result.ItemIDs, p.Items...)
		return revision != "storefront-original" || len(p.Items) > 0
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// PaginationAssertion evaluates the M1 expectation against a completed consumer observation.
func PaginationAssertion(out *ConsumerOutput) string {
	if out == nil || out.ItemIDs == nil || len(out.RequestedCursors) == 0 {
		return "interrupted"
	}
	if slices.Equal(out.ItemIDs, []string{"B"}) {
		return "passed"
	}
	return "failed"
}

// ClassifyImpact applies the same seeded-catalog assertion to two completed runs.
// A nil output represents missing evidence or an unsuccessful execution.
func ClassifyImpact(baseline, candidate *ConsumerOutput) string {
	base, cand := PaginationAssertion(baseline), PaginationAssertion(candidate)
	if base == "interrupted" || cand == "interrupted" {
		return "incomplete"
	}
	before, after := base == "passed", cand == "passed"
	switch {
	case before && after:
		return "passed"
	case before:
		return "newly exposed failure"
	case after:
		return "recovered"
	default:
		return "baseline failure"
	}
}
