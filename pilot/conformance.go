package pilot

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	client "microcks.io/go-client"
)

// CatalogConformance is the reviewed pagination schema expectation. Both
// named examples must agree with the overall result. The malformed response
// must fail because it is missing the required items array.
func CatalogConformance(result *client.TestResult, endpoint string, valid bool) error {
	observed, err := ObserveCatalogConformance(result, endpoint, valid)
	if err != nil {
		return err
	}
	if !observed.Agrees {
		return fmt.Errorf("unexpected Catalog conformance result: %+v", observed)
	}
	return nil
}

func missingItems(message *string) bool {
	return message != nil && strings.Contains(*message, "required property 'items' not found")
}

// CatalogConformanceResult retains assertion-relevant observations across
// retries. Microcks result IDs, timings and ephemeral endpoints are omitted.
type CatalogConformanceResult struct {
	Success bool                 `json:"success"`
	Steps   []CatalogExampleStep `json:"steps"`
	Agrees  bool                 `json:"agrees"`
}

type CatalogExampleStep struct {
	Example      string `json:"example"`
	Success      bool   `json:"success"`
	MissingItems bool   `json:"missingItems"`
}

// ObserveCatalogConformance returns an error when the required observations are
// incomplete. A complete observation carries the assertion verdict in Agrees.
func ObserveCatalogConformance(result *client.TestResult, endpoint string, valid bool) (CatalogConformanceResult, error) {
	if result == nil || result.InProgress || result.TestedEndpoint != endpoint {
		return CatalogConformanceResult{}, fmt.Errorf("conformance test did not complete against the requested endpoint")
	}
	if result.TestCaseResults == nil || len(*result.TestCaseResults) != 1 || (*result.TestCaseResults)[0].OperationName != "GET /items" {
		return CatalogConformanceResult{}, fmt.Errorf("expected a single conformance case for GET /items")
	}
	steps := (*result.TestCaseResults)[0].TestStepResults
	if steps == nil || len(*steps) != 2 {
		return CatalogConformanceResult{}, fmt.Errorf("expected both listItems example observations")
	}
	out := CatalogConformanceResult{Success: result.Success, Agrees: result.Success == valid}
	remaining := map[string]bool{"first": true, "continuation": true}
	for _, step := range *steps {
		if step.RequestName == nil || !remaining[*step.RequestName] {
			return CatalogConformanceResult{}, fmt.Errorf("missing or duplicate listItems example observation")
		}
		delete(remaining, *step.RequestName)
		missing := missingItems(step.Message)
		out.Steps = append(out.Steps, CatalogExampleStep{*step.RequestName, step.Success, missing})
		out.Agrees = out.Agrees && step.Success == valid && (valid || missing)
	}
	slices.SortFunc(out.Steps, func(a, b CatalogExampleStep) int { return cmp.Compare(a.Example, b.Example) })
	return out, nil
}
