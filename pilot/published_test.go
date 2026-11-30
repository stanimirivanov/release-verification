package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The case pins the fixture, consumer executables and live observations.
// Both CI callers execute it with the same replay and classification logic.
type paginationCase struct {
	Revision string     `json:"runnerRevision"`
	Bundle   string     `json:"bundleSHA256"`
	Live     []livePair `json:"live"`
}

var pilotOwners = map[string]string{"storefront-original": "Storefront", "storefront-corrected": "Storefront", "catalog-export": "Catalog Export"}

type caseRow struct {
	Consumer string `json:"consumer"`
	Owner    string `json:"owner"`
	Finding  string `json:"finding"`
}

func findings(c paginationCase, replay replayEvidence) ([]caseRow, bool) {
	type key struct{ consumer, variant string }
	cells := make(map[key]replayCell)
	complete := len(c.Live) == len(pilotOwners) && replay.BundleSHA == c.Bundle && len(replay.SchemaErrors) == 0
	for _, cell := range replay.Cells {
		k := key{cell.Consumer, cell.Provider}
		if _, exists := cells[k]; exists {
			complete = false
		}
		cells[k] = cell
	}
	var rows []caseRow
	seen := map[string]bool{}
	for _, p := range c.Live {
		owner := pilotOwners[p.Consumer]
		var outputs [2]*ConsumerOutput
		for i, source := range []liveAttempt{p.Baseline, p.Candidate} {
			variant := []string{"baseline", "candidate"}[i]
			k := key{p.Consumer, variant}
			cell := cells[k]
			delete(cells, k)
			if source.Provider == variant && source.Error == "" && cell.Error == "" &&
				cell.ConsumerSHA == p.ConsumerSHA && cell.ProviderSHA == source.ProviderSHA &&
				ReplayAgrees(source.Output, cell.Output) {
				outputs[i] = cell.Output
			}
		}
		finding := ClassifyImpact(outputs[0], outputs[1])
		if owner == "" || seen[p.Consumer] || !slices.Equal(p.Expected, []string{"B"}) || finding == "incomplete" || finding != p.Finding || finding != ClassifyImpact(p.Baseline.Output, p.Candidate.Output) {
			complete = false
		}
		seen[p.Consumer] = true
		rows = append(rows, caseRow{p.Consumer, owner, finding})
	}
	return rows, complete && len(cells) == 0
}

func TestPublishedPagination(t *testing.T) {
	path := os.Getenv("RV_BUNDLE")
	if path == "" {
		t.Skip("run rv replay with a published case")
	}
	out := os.Getenv("RV_EVIDENCE_DIR")
	report := struct {
		AssessmentRevision  string         `json:"assessmentRevision,omitempty"`
		LiveFinding         string         `json:"liveFinding,omitempty"`
		ReplayAgreement     string         `json:"replayAgreement"`
		ProviderConformance string         `json:"providerConformance"`
		Status              string         `json:"status"`
		CaseSHA             string         `json:"caseSHA256,omitempty"`
		Evidence            replayEvidence `json:"replay"`
		Findings            []caseRow      `json:"findings,omitempty"`
	}{Status: "incomplete", ReplayAgreement: "unavailable", ProviderConformance: "not evaluated",
		AssessmentRevision: os.Getenv("RV_ASSESSMENT_REVISION"), LiveFinding: os.Getenv("RV_LIVE_FINDING")}
	defer func() { writeReport(t, out, "shared-regression.json", report) }()
	bundle, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if digest(bundle) != os.Getenv("RV_SHA256") {
		t.Fatal("incomplete: bundle digest mismatch")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "pagination-case.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c paginationCase
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	report.CaseSHA = digest(data)
	if c.Revision == "" || c.Revision != os.Getenv("RV_REVISION") || c.Bundle != digest(bundle) || len(c.Live) != 3 {
		t.Fatal("incomplete: case identity or matrix mismatch")
	}
	binaries := map[string]string{}
	for _, p := range c.Live {
		if pilotOwners[p.Consumer] == "" || binaries[p.Consumer] != "" {
			t.Fatal("incomplete: invalid consumer registration")
		}
		binaries[p.Consumer] = buildVariant(t, t.Context(), "catalog-client", p.Consumer)
	}
	var agreed, complete bool
	report.Evidence, agreed = replayMatrix(t, bundle, c.Live, binaries, false)
	report.Findings, complete = findings(c, report.Evidence)
	for _, cell := range report.Evidence.Cells {
		if cell.Error == "" && !cell.Agrees {
			report.ReplayAgreement = "disagreed"
		}
	}
	for i := range report.Evidence.Cells {
		cell := &report.Evidence.Cells[i]
		cell.AssertionOutcome = PaginationAssertion(cell.Output)
	}
	if !agreed || !complete {
		t.Fatal("incomplete: replay differs from published case")
	}
	report.ReplayAgreement = "agreed"
	report.Status = "verified"
}

func publishCase(t *testing.T, out string, c paginationCase, e replayEvidence) {
	t.Helper()
	rows, complete := findings(c, e)
	if !complete {
		t.Fatal("incomplete: reduced fixture lacks matching live and replay matrices")
	}
	// Transient ports stay in the raw evidence. They are not inputs to the case.
	c.Live = slices.Clone(c.Live)
	for i := range c.Live {
		c.Live[i].Baseline.Endpoint = ""
		c.Live[i].Candidate.Endpoint = ""
	}
	writeReport(t, out, "pagination-case.json", c)
	caseSHA := fileDigest(t, filepath.Join(out, "pagination-case.json"))
	f := new(bytes.Buffer)
	fmt.Fprintf(f, "## Catalog pagination\n\nRunner revision `%s` · case SHA-256 `%s`\n\n", c.Revision, caseSHA)
	fmt.Fprintln(f, "| Owner | Consumer / binary SHA-256 | Expected IDs | Live baseline → candidate | Replay baseline → candidate | Finding |\n|---|---|---|---|---|---|")
	for i, p := range c.Live {
		var got [2][]string
		for _, cell := range e.Cells {
			if cell.Consumer == p.Consumer {
				if cell.Provider == "baseline" {
					got[0] = cell.Output.ItemIDs
				} else {
					got[1] = cell.Output.ItemIDs
				}
			}
		}
		fmt.Fprintf(f, "| %s | %s / `%s` | %q | %q → %q | %q → %q | %s |\n", rows[i].Owner, p.Consumer, p.ConsumerSHA, p.Expected, p.Baseline.Output.ItemIDs, p.Candidate.Output.ItemIDs, got[0], got[1], rows[i].Finding)
	}
	fmt.Fprintf(f, "\nProvider binaries (SHA-256) baseline `%s`, candidate `%s`.\n\nFrom this runner revision, with the artifact extracted under evidence/:\n\n", c.Live[0].Baseline.ProviderSHA, c.Live[0].Candidate.ProviderSHA)
	fmt.Fprintf(f, "\x60\x60\x60sh\ngo run ./cmd/rv replay --bundle evidence/run-3/%s.tar.gz --sha256 %s\n\x60\x60\x60\n", c.Bundle, c.Bundle)
	if err := os.WriteFile(filepath.Join(out, "summary.md"), f.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
}
