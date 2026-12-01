package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	microcks "microcks.io/testcontainers-go"
)

type replayCell struct {
	AssertionOutcome string          `json:"assertionOutcome,omitempty"`
	Consumer         string          `json:"consumer"`
	ConsumerSHA      string          `json:"consumerSHA256"`
	Provider         string          `json:"simulatedProvider"`
	ProviderSHA      string          `json:"capturedProviderSHA256"`
	Endpoint         string          `json:"microcksEndpoint"`
	Output           *ConsumerOutput `json:"output"`
	Error            string          `json:"error,omitempty"`
	Agrees           bool            `json:"agreesWithLive"`
}

type replayEvidence struct {
	BundleSHA         string             `json:"bundleSHA256"`
	CaptureProvenance string             `json:"captureProvenance"`
	SchemaErrors      []string           `json:"schemaErrors,omitempty"`
	SchemaDiagnostics []schemaDiagnostic `json:"schemaDiagnostics,omitempty"`
	PageErrors        []string           `json:"pageErrors,omitempty"`
	Failures          []replayFailure    `json:"failures,omitempty"`
	Cells             []replayCell       `json:"cells"`
	pages             [2][]Exchange
}

type schemaDiagnostic struct {
	Variant string `json:"variant"`
	Page    int    `json:"page"`
	Cursor  string `json:"cursor"`
	Error   string `json:"error"`
}

type replayFailure struct {
	Stage    string `json:"stage"`
	Variant  string `json:"variant,omitempty"`
	Artifact string `json:"artifact,omitempty"`
	Error    string `json:"error"`
}

// A malformed page affects a completed cell if its consumer requested that cursor.
func (e replayEvidence) hasInvalidPage(cell replayCell) bool {
	if cell.Output == nil {
		return false
	}
	for _, diagnostic := range e.SchemaDiagnostics {
		if diagnostic.Variant == cell.Provider && slices.Contains(cell.Output.RequestedCursors, diagnostic.Cursor) {
			return true
		}
	}
	return false
}

func (e replayEvidence) failureStage() string {
	if len(e.Failures) != 0 {
		return e.Failures[0].Stage
	}
	if len(e.SchemaDiagnostics) != 0 {
		return "replay schema"
	}
	if len(e.PageErrors) != 0 {
		return "replay pages"
	}
	for _, cell := range e.Cells {
		if cell.Error != "" {
			return "replay consumer"
		}
	}
	return "replay comparison"
}

type comparisonReport struct {
	Status          string           `json:"status"`
	Stage           string           `json:"stage,omitempty"`
	Error           string           `json:"error,omitempty"`
	RunnerRevision  string           `json:"runnerRevision,omitempty"`
	Live            []livePair       `json:"live"`
	Contract        string           `json:"contractSHA256"`
	Reduced         string           `json:"reducedBundleSHA256"`
	ProvenanceIndex string           `json:"captureProvenanceIndex,omitempty"`
	Trials          []ReductionTrial `json:"trials"`
	Replays         []replayEvidence `json:"replays"`
}

func replayMatrix(t *testing.T, packaged *catalogBundle, live []livePair, binaries map[string]string, fullPages bool) (replayEvidence, bool) {
	t.Helper()
	evidence := replayEvidence{BundleSHA: packaged.sha, CaptureProvenance: packaged.provenanceStatus()}
	failed := func(t *testing.T, stage, variant, artifact string, err error) {
		t.Helper()
		evidence.Failures = append(evidence.Failures, replayFailure{stage, variant, artifact, err.Error()})
		t.Error(err)
	}
	dir := t.TempDir()
	if err := stageCatalogBundle(dir, packaged); err != nil {
		failed(t, "fixture staging", "", "", err)
		return evidence, false
	}

	schema, err := catalogResponseSchema()
	if err != nil {
		failed(t, "replay schema", "", "", err)
		return evidence, false
	}
	verified := true
	for i, capture := range packaged.manifest.Sources {
		variant := capture.Variant
		t.Run(variant, func(t *testing.T) {
			for _, pair := range live {
				source := [2]liveAttempt{pair.Baseline, pair.Candidate}[i]
				if capture.Variant != source.Provider || capture.ProviderSHA != source.ProviderSHA {
					failed(t, "capture identity", variant, "", fmt.Errorf("incomplete: %s capture identity mismatch", variant))
					return
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
			defer cancel()
			// Retain the container handle even when startup fails after creation.
			container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{
					Image:        microcksImage,
					ExposedPorts: []string{microcks.DefaultHttpPort, microcks.DefaultGrpcPort},
					WaitingFor:   wait.ForLog("Started MicrocksApplication"),
				},
				Started: true,
			})
			if container != nil {
				defer func() {
					cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
					defer stop()
					if err := container.Terminate(cleanup); err != nil {
						failed(t, "microcks cleanup", variant, "", err)
					}
				}()
			}
			if err != nil {
				failed(t, "microcks startup", variant, "", err)
				return
			}
			mc := &microcks.MicrocksContainer{Container: container}
			const contract = "catalog.openapi.yaml"
			if status, err := mc.ImportAsMainArtifact(ctx, filepath.Join(dir, contract)); err != nil || status != 201 {
				failed(t, "microcks import", variant, contract, fmt.Errorf("import %s: %d %v", contract, status, err))
				return
			}
			for _, name := range []string{capture.HAR, "replay-metadata.yaml"} {
				status, err := mc.ImportAsSecondaryArtifact(ctx, filepath.Join(dir, name))
				if err != nil || status != 201 {
					failed(t, "microcks import", variant, name, fmt.Errorf("import %s: %d %v", name, status, err))
					return
				}
			}
			endpoint, err := mc.RestMockEndpoint(ctx, "Catalog", "1.0.0")
			if err != nil {
				failed(t, "microcks endpoint", variant, "", err)
				return
			}
			pageNumber := 0
			pages, err := observePages(ctx, endpoint, func(p Exchange) {
				pageNumber++
				var body any
				err := json.Unmarshal(p.Body, &body)
				if err == nil {
					err = schema.Validate(body)
				}
				if err != nil {
					verified = false
					evidence.SchemaErrors = append(evidence.SchemaErrors, err.Error())
					evidence.SchemaDiagnostics = append(evidence.SchemaDiagnostics, schemaDiagnostic{variant, pageNumber, p.Cursor, err.Error()})
				}
			})
			evidence.pages[i] = pages
			if err != nil {
				stage := "replay observation"
				if n := len(evidence.SchemaDiagnostics); n != 0 && evidence.SchemaDiagnostics[n-1].Variant == variant && evidence.SchemaDiagnostics[n-1].Page == pageNumber {
					stage = "replay schema"
				}
				failed(t, stage, variant, "", err)
			}
			if fullPages {
				if err := compareCatalogPages(packaged.captures[i].Exchanges, pages); err != nil {
					verified = false
					evidence.PageErrors = append(evidence.PageErrors, variant+": "+err.Error())
				}
			}
			for _, pair := range live {
				source := [2]liveAttempt{pair.Baseline, pair.Candidate}[i]
				binary := binaries[pair.Consumer]
				sha, err := fileDigest(binary)
				if err == nil && sha != pair.ConsumerSHA {
					err = fmt.Errorf("consumer identity changed for %s", pair.Consumer)
				}
				cell := replayCell{Consumer: pair.Consumer, ConsumerSHA: sha, Provider: variant, ProviderSHA: source.ProviderSHA, Endpoint: endpoint}
				if err != nil {
					failed(t, "consumer identity", variant, pair.Consumer, err)
					cell.Error = err.Error()
				} else {
					cell.Output, err = runConsumer(ctx, binary, endpoint)
					if err != nil {
						cell.Error = err.Error()
					}
				}
				cell.Agrees = cell.Error == "" && !evidence.hasInvalidPage(cell) && ReplayAgrees(source.Output, cell.Output)
				verified = verified && cell.Agrees
				evidence.Cells = append(evidence.Cells, cell)
			}
		})
	}
	return evidence, verified && len(evidence.Cells) == 6 && !t.Failed()
}

func TestReduceCatalog(t *testing.T) {
	out := os.Getenv("RV_EVIDENCE_DIR")
	report := comparisonReport{
		Status: "incomplete", Stage: "live comparison", Contract: digest(contractBytes),
		RunnerRevision: os.Getenv("RV_REVISION"),
	}
	if out != "" {
		const name = "consumer-reduction.json"
		clearPublishedResults := func() {
			for _, name := range []string{"pagination-case.json", "summary.md", "shared-regression.json"} {
				if err := os.Remove(filepath.Join(out, name)); err != nil && !os.IsNotExist(err) {
					t.Error(err)
				}
			}
		}
		writeReport(t, out, name, report)
		clearPublishedResults()
		defer func() {
			if t.Failed() {
				clearPublishedResults()
			}
			writeReport(t, out, name, report)
		}()
		if t.Failed() {
			report.Stage = "publication"
			return
		}
	}
	// runLiveMatrix waits for every provider process to exit via subtest cleanup.
	live, binaries, captures, failure := runLiveMatrix(t)
	report.Live = live
	if failure != nil {
		report.Stage = failure.stage
		report.Error = failure.err.Error()
		t.Fatal(failure.err)
	}
	if t.Failed() {
		for _, pair := range live {
			if pair.Baseline.Error != "" || pair.Candidate.Error != "" {
				report.Stage = "live consumer"
				break
			}
		}
		return
	}
	report.Stage = "capture identity"
	for _, p := range live {
		if p.Baseline.ProviderSHA != captures[0].Build || p.Candidate.ProviderSHA != captures[1].Build {
			t.Fatalf("capture identity differs from live provider for %s", p.Consumer)
		}
	}
	report.Stage = "fixture reduction"
	reduced, trials, err := ReduceCatalog(captures[0], captures[1], func(bundle []byte) (bool, error) {
		original := len(report.Replays) == 0
		packaged, err := readCatalogBundle(bundle)
		if err != nil {
			return false, err
		}
		if out != "" && original {
			if _, err := WriteBundle(out, bundle); err != nil {
				return false, err
			}
			report.ProvenanceIndex, err = retainComparisonCaptures(out, captures, packaged)
			if err != nil {
				return false, err
			}
		}
		var evidence replayEvidence
		var agrees bool
		ran := t.Run(fmt.Sprintf("trial-%d", len(report.Replays)), func(t *testing.T) { evidence, agrees = replayMatrix(t, packaged, live, binaries, original) })
		report.Replays = append(report.Replays, evidence)
		if !ran {
			report.Stage = evidence.failureStage()
			return false, fmt.Errorf("replay setup or execution failed")
		}
		if original && !agrees {
			report.Stage = evidence.failureStage()
		}
		return agrees, nil
	})
	report.Trials = trials
	if reduced != nil {
		report.Reduced = digest(reduced)
		if out != "" {
			if _, writeErr := WriteBundle(out, reduced); writeErr != nil {
				report.Stage = "publication"
				report.Error = writeErr.Error()
				t.Fatal(writeErr)
			}
		}
	}
	if err != nil {
		report.Error = err.Error()
		t.Fatal(err)
	}
	report.Stage = "reduction assertions"
	if len(trials) != 3 || !trials[0].Verified || trials[1].Field != "scannedCount" || !trials[1].Verified || trials[2].Field != "nextCursor" || trials[2].Verified || digest(reduced) != trials[1].Digest {
		if len(trials) > 1 && !trials[1].Verified && len(report.Replays) > 1 {
			report.Stage = report.Replays[1].failureStage()
		}
		t.Fatalf("unexpected reduction: %+v", trials)
	}
	// The separate accepted trial may omit the scan count, with every other
	// observed response field and cursor unchanged.
	for i, original := range report.Replays[0].pages {
		expected := make([]Exchange, len(original))
		for j, x := range original {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(x.Body, &fields); err != nil {
				t.Fatal(err)
			}
			if _, ok := fields["scannedCount"]; !ok {
				t.Fatalf("missing scan count in %s original page %d", catalogVariants[i], j+1)
			}
			delete(fields, "scannedCount")
			var err error
			x.Body, err = json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			expected[j] = x
		}
		if err := compareCatalogPages(expected, report.Replays[1].pages[i]); err != nil {
			t.Fatalf("%s scan-count reduction: %v", catalogVariants[i], err)
		}
	}

	// Removing the cursor is schema-valid but prevents the two healthy clients
	// reaching B. The original Storefront still returns its observed empty list.
	broken := report.Replays[2]
	if len(broken.SchemaErrors) != 0 {
		t.Fatal(broken.SchemaErrors)
	}
	for _, cell := range broken.Cells {
		shouldAgree := cell.Provider == "baseline" || cell.Consumer == "storefront-original"
		if cell.Error != "" || cell.Agrees != shouldAgree || (!shouldAgree && (len(cell.Output.ItemIDs) != 0 || len(cell.Output.RequestedCursors) != 1)) {
			t.Fatalf("unexpected negative control: %+v", cell)
		}
	}
	if out != "" && report.RunnerRevision != "" {
		report.Stage = "publication"
		publishCase(t, out, paginationCase{report.RunnerRevision, report.Reduced, live}, report.Replays[1])
	}
	report.Status = "verified"
	report.Stage = ""
}
