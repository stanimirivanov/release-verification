package pilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
	Consumer     string            `json:"consumer"`
	Owner        string            `json:"owner"`
	Finding      string            `json:"finding"`
	LiveFinding  string            `json:"liveFinding"`
	Reproduction map[string]string `json:"reproduction"`
}

func findings(c paginationCase, replay replayEvidence) ([]caseRow, bool) {
	type key struct{ consumer, variant string }
	cells := make(map[key]replayCell)
	complete := len(c.Live) == len(pilotOwners) && replay.BundleSHA == c.Bundle &&
		len(replay.SchemaErrors) == 0 && len(replay.SchemaDiagnostics) == 0 &&
		len(replay.PageErrors) == 0 && len(replay.Failures) == 0
	for _, cell := range replay.Cells {
		k := key{cell.Consumer, cell.Provider}
		if _, exists := cells[k]; exists {
			complete = false
			cell.Error = "duplicate observation"
		}
		cells[k] = cell
	}
	var rows []caseRow
	seen := map[string]bool{}
	for _, p := range c.Live {
		owner := pilotOwners[p.Consumer]
		var outputs [2]*ConsumerOutput
		reproduction := make(map[string]string, len(catalogVariants))
		for i, source := range []liveAttempt{p.Baseline, p.Candidate} {
			variant := catalogVariants[i]
			k := key{p.Consumer, variant}
			cell := cells[k]
			delete(cells, k)
			reproduction[variant] = "incomplete"
			if replay.hasInvalidPage(cell) || source.Provider != variant || source.Error != "" || cell.Error != "" ||
				cell.ConsumerSHA != p.ConsumerSHA || cell.ProviderSHA != source.ProviderSHA ||
				PaginationAssertion(source.Output) == "interrupted" || PaginationAssertion(cell.Output) == "interrupted" {
				continue
			}
			reproduction[variant] = "disagreed"
			if ReplayAgrees(source.Output, cell.Output) {
				reproduction[variant] = "agreed"
				outputs[i] = cell.Output
			}
		}
		finding := ClassifyImpact(outputs[0], outputs[1])
		liveFinding := ClassifyImpact(p.Baseline.Output, p.Candidate.Output)
		if owner == "" || seen[p.Consumer] || !slices.Equal(p.Expected, []string{"B"}) || finding == "incomplete" || finding != p.Finding || finding != liveFinding {
			complete = false
		}
		seen[p.Consumer] = true
		rows = append(rows, caseRow{p.Consumer, owner, finding, liveFinding, reproduction})
	}
	return rows, complete && len(cells) == 0
}

func TestFindingsPreserveReplayObservationsOutsideFailureScope(t *testing.T) {
	liveBaseline := &ConsumerOutput{ItemIDs: []string{"B"}, RequestedCursors: []string{""}}
	liveOriginal := &ConsumerOutput{ItemIDs: []string{}, RequestedCursors: []string{""}}
	liveExport := &ConsumerOutput{ItemIDs: []string{"B"}, RequestedCursors: []string{"", "C"}}
	replayExport := &ConsumerOutput{ItemIDs: []string{"B"}, RequestedCursors: []string{"", "page-1"}}
	var c paginationCase
	e := replayEvidence{
		SchemaDiagnostics: []schemaDiagnostic{{"candidate", 2, "page-1", "invalid nextCursor"}},
		Failures: []replayFailure{
			{Stage: "consumer identity", Variant: "baseline", Artifact: "storefront-corrected", Error: "missing binary"},
			{Stage: "microcks cleanup", Variant: "candidate", Error: "cleanup deadline exceeded"},
		},
	}
	for _, consumer := range []string{"storefront-original", "catalog-export", "storefront-corrected"} {
		p := livePair{
			Consumer: consumer, ConsumerSHA: consumer + "-sha", Expected: []string{"B"},
			Baseline:  liveAttempt{Provider: "baseline", ProviderSHA: "baseline-sha", Output: liveBaseline},
			Candidate: liveAttempt{Provider: "candidate", ProviderSHA: "candidate-sha", Output: liveExport},
			Finding:   "passed",
		}
		candidate := replayExport
		if consumer == "storefront-original" {
			p.Candidate.Output = liveOriginal
			p.Finding = "newly exposed failure"
			candidate = liveOriginal
		}
		c.Live = append(c.Live, p)
		e.Cells = append(e.Cells, replayCell{Consumer: consumer, ConsumerSHA: p.ConsumerSHA, Provider: "candidate", ProviderSHA: p.Candidate.ProviderSHA, Output: candidate})
		if consumer != "storefront-corrected" {
			e.Cells = append(e.Cells, replayCell{Consumer: consumer, ConsumerSHA: p.ConsumerSHA, Provider: "baseline", ProviderSHA: p.Baseline.ProviderSHA, Output: liveBaseline})
		}
	}
	got, complete := findings(c, e)
	if complete || len(got) != 3 {
		t.Fatalf("got %+v, complete=%v", got, complete)
	}
	for i, want := range []struct{ finding, baseline, candidate string }{
		{"newly exposed failure", "agreed", "agreed"},
		{"incomplete", "agreed", "incomplete"},
		{"incomplete", "incomplete", "incomplete"},
	} {
		if got[i].Finding != want.finding || got[i].Reproduction["baseline"] != want.baseline || got[i].Reproduction["candidate"] != want.candidate {
			t.Errorf("%s: got %+v; want %+v", got[i].Consumer, got[i], want)
		}
	}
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
		Stage               string         `json:"stage,omitempty"`
		CaseSHA             string         `json:"caseSHA256,omitempty"`
		Evidence            replayEvidence `json:"replay"`
		Findings            []caseRow      `json:"findings,omitempty"`
	}{Status: "incomplete", Stage: "replay inputs", ReplayAgreement: "unavailable", ProviderConformance: "not evaluated",
		AssessmentRevision: os.Getenv("RV_ASSESSMENT_REVISION"), LiveFinding: os.Getenv("RV_LIVE_FINDING")}
	writeReport(t, out, "shared-regression.json", report)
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
	if c.Bundle != digest(bundle) || len(c.Live) != 3 {
		t.Fatal("incomplete: case identity or matrix mismatch")
	}
	packaged, err := readCatalogBundle(bundle)
	if err != nil {
		t.Fatalf("incomplete: %v", err)
	}
	report.Evidence.BundleSHA = packaged.sha
	report.Evidence.CaptureProvenance = packaged.provenanceStatus()
	if c.Revision == "" || c.Revision != os.Getenv("RV_REVISION") {
		t.Fatal("incomplete: runner revision mismatch")
	}
	report.Stage = "consumer build"
	binaries := map[string]string{}
	for _, p := range c.Live {
		if pilotOwners[p.Consumer] == "" || binaries[p.Consumer] != "" {
			t.Fatal("incomplete: invalid consumer registration")
		}
		binary, err := buildVariant(t, t.Context(), "catalog-client", p.Consumer)
		if err != nil {
			t.Fatal(err)
		}
		binaries[p.Consumer] = binary
	}
	var agreed, complete bool
	report.Evidence, agreed = replayMatrix(t, packaged, c.Live, binaries, false)
	report.Findings, complete = findings(c, report.Evidence)
	for _, row := range report.Findings {
		if row.Reproduction["baseline"] == "disagreed" || row.Reproduction["candidate"] == "disagreed" {
			report.ReplayAgreement = "disagreed"
			break
		}
	}
	for i := range report.Evidence.Cells {
		cell := &report.Evidence.Cells[i]
		cell.AssertionOutcome = PaginationAssertion(cell.Output)
	}
	if !agreed || !complete {
		report.Stage = report.Evidence.failureStage()
		t.Fatal("incomplete: replay differs from published case")
	}
	report.ReplayAgreement = "agreed"
	report.Status = "verified"
	report.Stage = ""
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
	caseSHA, err := fileDigest(filepath.Join(out, "pagination-case.json"))
	if err != nil {
		t.Fatal(err)
	}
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
	fmt.Fprintf(f, "\nProvider binaries (SHA-256) baseline `%s`, candidate `%s`.\n\n", c.Live[0].Baseline.ProviderSHA, c.Live[0].Candidate.ProviderSHA)
	bundleDir, replayOut := out, out
	if downloadDir := os.Getenv("RV_REPLAY_DOWNLOAD_DIR"); downloadDir != "" {
		bundleDir, replayOut = downloadDir, "replay-result"
		fmt.Fprintln(f, "Check out this runner revision and extract the artifact under `evidence/`.")
	} else {
		fmt.Fprintln(f, "Run this command from the repository root at this runner revision.")
	}
	fmt.Fprintf(f, "\n\x60\x60\x60sh\ngo run ./cmd/rv replay --bundle %s --sha256 %s --out %s\n\x60\x60\x60\n",
		shellWord(filepath.Join(bundleDir, c.Bundle+".tar.gz")), c.Bundle, shellWord(replayOut))
	if err := writeArtifact(filepath.Join(out, "summary.md"), f.Bytes()); err != nil {
		t.Fatal(err)
	}
}

func shellWord(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func TestHistoricalProvenanceSurvivesRunnerMismatch(t *testing.T) {
	captures := catalogCaptures()
	archive, err := PackageCatalog(captures[0], captures[1])
	if err != nil {
		t.Fatal(err)
	}
	packaged, err := readCatalogBundle(archive)
	if err != nil {
		t.Fatal(err)
	}
	useLegacyManifest(&packaged.manifest, packaged.files)
	packaged.files["manifest.json"], err = json.Marshal(packaged.manifest)
	if err != nil {
		t.Fatal(err)
	}
	var members []bundleFile
	for name, data := range packaged.files {
		members = append(members, bundleFile{name, data})
	}
	archive, err = writeBundleArchive(members)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path, err := WriteBundle(dir, archive)
	if err != nil {
		t.Fatal(err)
	}
	sha := digest(archive)
	writeReport(t, dir, "pagination-case.json", paginationCase{Revision: strings.Repeat("a", 40), Bundle: sha, Live: make([]livePair, 3)})
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPublishedPagination$")
	cmd.Env = append(os.Environ(), "RV_BUNDLE="+path, "RV_SHA256="+sha, "RV_EVIDENCE_DIR="+dir, "RV_REVISION="+strings.Repeat("b", 40))
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("historical case bypassed its runner pin: %s", output)
	}
	data, err := os.ReadFile(filepath.Join(dir, "shared-regression.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Status   string
		Evidence replayEvidence `json:"replay"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Status != "incomplete" || report.Evidence.BundleSHA != sha ||
		report.Evidence.CaptureProvenance != "historical raw capture unavailable" || len(report.Evidence.Cells) != 0 {
		t.Fatalf("unexpected historical admission report: %s", data)
	}
	if !bytes.Contains(output, []byte("runner revision mismatch")) {
		t.Fatalf("expected the runner pin to stop replay: %s", output)
	}
}
