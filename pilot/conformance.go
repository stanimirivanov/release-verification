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
	if result == nil || result.InProgress || result.TestedEndpoint != endpoint || result.Success != valid || result.TestCaseResults == nil {
		return fmt.Errorf("unexpected conformance result: %+v", result)
	}
	cases := *result.TestCaseResults
	if len(cases) != 1 || cases[0].TestStepResults == nil || len(*cases[0].TestStepResults) != 2 {
		return fmt.Errorf("expected both listItems examples: %+v", cases)
	}
	remaining := map[string]bool{"first": true, "continuation": true}
	for _, step := range *cases[0].TestStepResults {
		if step.RequestName == nil || !remaining[*step.RequestName] {
			return fmt.Errorf("missing or duplicate example name")
		}
		delete(remaining, *step.RequestName)
		if step.Success != valid || (!valid && !missingItems(step.Message)) {
			return fmt.Errorf("unexpected schema result for example %s", *step.RequestName)
		}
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

func ObserveCatalogConformance(result *client.TestResult, endpoint string, valid bool) (CatalogConformanceResult, error) {
	if result == nil || result.InProgress || result.TestedEndpoint != endpoint {
		return CatalogConformanceResult{}, fmt.Errorf("conformance test did not complete against the requested endpoint")
	}
	out := CatalogConformanceResult{Success: result.Success, Steps: []CatalogExampleStep{}, Agrees: CatalogConformance(result, endpoint, valid) == nil}
	if result.TestCaseResults != nil {
		for _, test := range *result.TestCaseResults {
			if test.TestStepResults != nil {
				for _, step := range *test.TestStepResults {
					var name string
					if step.RequestName != nil {
						name = *step.RequestName
					}
					out.Steps = append(out.Steps, CatalogExampleStep{name, step.Success, missingItems(step.Message)})
				}
			}
		}
	}
	slices.SortFunc(out.Steps, func(a, b CatalogExampleStep) int { return cmp.Compare(a.Example, b.Example) })
	return out, nil
}
