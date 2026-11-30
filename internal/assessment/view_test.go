package assessment

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

func TestAudienceAndFieldProjection(t *testing.T) {
	reg := registration.Registration{Consumer: "example/shop", Owner: "private-owner", Assertion: "private-expectation", Disclosure: registration.Disclosure{Audience: []string{"github:example/api"}, Fields: []string{"outcome", "consumer", "output.items", "output.nested"}}}
	pop := registration.Population{SnapshotRevision: "population", Snapshot: registration.Snapshot{Provider: "example/api", Obligations: []registration.Obligation{{Receipt: registration.Receipt{Registration: reg}}}}}
	result := &live.Report{Finding: "newly exposed failure", Attempts: []live.Attempt{{Side: "candidate", ID: "private-attempt", Output: map[string]any{"items": []any{"B"}, "capture": "https://example.test/private-capture", "nested": map[string]any{"token": "private-token"}}}}}
	renderPage := func() string {
		page := render(pop, live.Input{}, []*live.Report{result}, "assessment", nil, nil)
		data, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"private-owner", "private-expectation", "private-attempt", "private-capture", "private-token", "https://example.test"} {
			if strings.Contains(string(data), secret) {
				t.Fatalf("published %s", secret)
			}
		}
		return page.Summary + "\n" + page.Detail
	}
	allowed := renderPage()
	for _, want := range []string{"1 newly broken", "example/shop", "items="} {
		if !strings.Contains(allowed, want) {
			t.Fatalf("missing %s", want)
		}
	}
	// A repository link can be opened by every reader, including readers without capture access.
	// A field grant alone or audience grant alone cannot authorize a conclusion.
	for _, policy := range []registration.Disclosure{{Audience: []string{"private-team"}, Fields: reg.Disclosure.Fields}, {Audience: reg.Disclosure.Audience, Fields: []string{"consumer", "output.items"}}} {
		pop.Obligations[0].Registration.Disclosure = policy
		page := renderPage()
		if !strings.Contains(page, "impact unknown") || strings.Contains(page, "example/shop") || strings.Contains(page, "newly broken") || strings.Contains(page, "items=") {
			t.Fatalf("restricted registration visible: %s", page)
		}
	}
}

func TestEmptyPopulationIsUnknown(t *testing.T) {
	page := render(registration.Population{}, live.Input{}, nil, "assessment", nil, nil)
	for _, surface := range []string{page.Summary, page.Detail} {
		if !strings.Contains(surface, "No registered consumers. Consumer impact unknown.") {
			t.Fatal(surface)
		}
	}
}

func TestMultipleChecksCountOneConsumerRevision(t *testing.T) {
	rows := []row{{consumerKey: "one", Status: "newly exposed failure"}, {consumerKey: "one", Status: "pending"}, {consumerKey: "two", Status: "passed"}}
	summary, detail := surfaces(rows, publication{}, registration.Population{}, live.Input{})
	if !strings.Contains(summary, "1 newly broken · 1 passed") || strings.Contains(summary, "1 pending") || !strings.Contains(detail, "### pending") {
		t.Fatalf("summary=%q detail=%q", summary, detail)
	}
}
