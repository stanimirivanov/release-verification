package pilot

import (
	"testing"

	client "microcks.io/go-client"
)

func TestObserveCatalogConformanceDistinguishesMissingEvidenceFromFailure(t *testing.T) {
	const endpoint = "http://catalog.example"
	first := "first"
	continuation := "continuation"
	missingItems := "required property 'items' not found"
	otherError := "unexpected HTTP status"
	validSteps := []client.TestStepResult{
		{RequestName: &first, Success: true},
		{RequestName: &continuation, Success: true},
	}
	malformedSteps := []client.TestStepResult{
		{RequestName: &first, Message: &missingItems},
		{RequestName: &continuation, Message: &missingItems},
	}
	cases := func(operation string, steps *[]client.TestStepResult) *[]client.TestCaseResult {
		return &[]client.TestCaseResult{{OperationName: operation, TestStepResults: steps}}
	}

	for _, test := range []struct {
		name        string
		cases       *[]client.TestCaseResult
		valid       bool
		success     bool
		interrupted bool
		agrees      bool
	}{
		{name: "missing cases", valid: true, interrupted: true},
		{name: "empty cases", cases: &[]client.TestCaseResult{}, valid: true, interrupted: true},
		{name: "missing operation", cases: cases("", &validSteps), valid: true, interrupted: true},
		{name: "unrelated operation", cases: cases("HEAD /items", &validSteps), valid: true, interrupted: true},
		{name: "missing steps", cases: cases("GET /items", nil), interrupted: true},
		{name: "empty steps", cases: cases("GET /items", &[]client.TestStepResult{}), interrupted: true},
		{name: "missing continuation", cases: cases("GET /items", &[]client.TestStepResult{validSteps[0]}), valid: true, interrupted: true},
		{name: "unnamed continuation", cases: cases("GET /items", &[]client.TestStepResult{validSteps[0], {Success: true}}), valid: true, interrupted: true},
		{name: "duplicated first", cases: cases("GET /items", &[]client.TestStepResult{validSteps[0], validSteps[0]}), valid: true, interrupted: true},
		{name: "valid examples", cases: cases("GET /items", &validSteps), valid: true, success: true, agrees: true},
		{name: "valid examples rejected", cases: cases("GET /items", &[]client.TestStepResult{{RequestName: &first, Message: &otherError}, validSteps[1]}), valid: true},
		{name: "malformed examples rejected for missing items", cases: cases("GET /items", &malformedSteps), agrees: true},
		{name: "malformed example rejected for wrong reason", cases: cases("GET /items", &[]client.TestStepResult{{RequestName: &first, Message: &otherError}, malformedSteps[1]})},
		{name: "malformed example accepted", cases: cases("GET /items", &[]client.TestStepResult{validSteps[0], malformedSteps[1]})},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := &client.TestResult{TestedEndpoint: endpoint, Success: test.success, TestCaseResults: test.cases}
			observed, err := ObserveCatalogConformance(result, endpoint, test.valid)
			if test.interrupted {
				if err == nil {
					t.Fatalf("expected incomplete evidence, got %+v", observed)
				}
				return
			}
			if err != nil || observed.Agrees != test.agrees {
				t.Fatalf("expected a complete observation with agrees=%t, got %+v, %v", test.agrees, observed, err)
			}
			if len(observed.Steps) != 2 || observed.Steps[0].Example != "continuation" || observed.Steps[1].Example != "first" {
				t.Fatalf("expected both observations in stable order, got %+v", observed.Steps)
			}
		})
	}
}
