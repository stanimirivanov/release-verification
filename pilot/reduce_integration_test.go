package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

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
	BundleSHA         string       `json:"bundleSHA256"`
	CaptureProvenance string       `json:"captureProvenance"`
	SchemaErrors      []string     `json:"schemaErrors,omitempty"`
	PageErrors        []string     `json:"pageErrors,omitempty"`
	Cells             []replayCell `json:"cells"`
	pages             [2][]Exchange
}

func replayMatrix(t *testing.T, packaged *catalogBundle, live []livePair, binaries map[string]string, fullPages bool) (replayEvidence, bool) {
	t.Helper()
	dir := stageCatalogBundle(t, packaged)
	for _, p := range live {
		for i, source := range []liveAttempt{p.Baseline, p.Candidate} {
			capture := packaged.manifest.Sources[i]
			if capture.Variant != source.Provider || capture.ProviderSHA != source.ProviderSHA {
				t.Fatalf("incomplete: %s capture identity mismatch", source.Provider)
			}
		}
	}

	schema, err := catalogResponseSchema()
	if err != nil {
		t.Fatal(err)
	}
	evidence := replayEvidence{BundleSHA: packaged.sha, CaptureProvenance: packaged.provenanceStatus()}
	verified := true
	for i, capture := range packaged.manifest.Sources {
		variant := capture.Variant
		t.Run(variant, func(t *testing.T) {
			mc, err := microcks.Run(t.Context(), microcksImage, microcks.WithMainArtifact(filepath.Join(dir, "catalog.openapi.yaml")))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if err := mc.Terminate(ctx); err != nil {
					t.Error(err)
				}
			}()
			for _, name := range []string{capture.HAR, "replay-metadata.yaml"} {
				status, err := mc.ImportAsSecondaryArtifact(t.Context(), filepath.Join(dir, name))
				if err != nil || status != 201 {
					t.Fatalf("import %s: %d %v", name, status, err)
				}
			}
			endpoint, err := mc.RestMockEndpoint(t.Context(), "Catalog", "1.0.0")
			if err != nil {
				t.Fatal(err)
			}
			pages, err := Observe(t.Context(), endpoint)
			if err != nil {
				t.Fatal(err)
			}
			evidence.pages[i] = pages
			if fullPages {
				if err := compareCatalogPages(packaged.captures[i].Exchanges, pages); err != nil {
					verified = false
					evidence.PageErrors = append(evidence.PageErrors, variant+": "+err.Error())
				}
			}
			for _, p := range pages {
				var body any
				if err := json.Unmarshal(p.Body, &body); err != nil {
					t.Fatal(err)
				}
				if err := schema.Validate(body); err != nil {
					verified = false
					evidence.SchemaErrors = append(evidence.SchemaErrors, err.Error())
				}
			}
			for _, pair := range live {
				source := pair.Baseline
				if variant == "candidate" {
					source = pair.Candidate
				}
				binary := binaries[pair.Consumer]
				sha := fileDigest(t, binary)
				if sha != pair.ConsumerSHA {
					t.Fatalf("consumer identity changed for %s", pair.Consumer)
				}
				out, err := runConsumer(t.Context(), binary, endpoint)
				cell := replayCell{Consumer: pair.Consumer, ConsumerSHA: sha, Provider: variant, ProviderSHA: source.ProviderSHA, Endpoint: endpoint, Output: out}
				if err != nil {
					cell.Error = err.Error()
				}
				cell.Agrees = err == nil && ReplayAgrees(source.Output, out)
				verified = verified && cell.Agrees
				evidence.Cells = append(evidence.Cells, cell)
			}
		})
	}
	return evidence, verified && len(evidence.Cells) == 6 && !t.Failed()
}

func TestReduceCatalog(t *testing.T) {
	// runLiveMatrix waits for every provider process to exit via subtest cleanup.
	live, binaries, captures := runLiveMatrix(t)
	if t.Failed() {
		return
	}
	for _, p := range live {
		if p.Baseline.ProviderSHA != captures[0].Build || p.Candidate.ProviderSHA != captures[1].Build {
			t.Fatalf("capture identity differs from live provider for %s", p.Consumer)
		}
	}
	out := os.Getenv("RV_EVIDENCE_DIR")
	if out != "" {
		if err := os.MkdirAll(out, 0755); err != nil {
			t.Fatal(err)
		}
	}
	var attempts []replayEvidence
	var provenanceIndex string
	reduced, trials, err := ReduceCatalog(captures[0], captures[1], func(bundle []byte) (bool, error) {
		original := len(attempts) == 0
		packaged, err := readCatalogBundle(bundle)
		if err != nil {
			return false, err
		}
		if out != "" && original {
			if _, err := WriteBundle(out, bundle); err != nil {
				return false, err
			}
			provenanceIndex, err = retainComparisonCaptures(out, captures, packaged)
			if err != nil {
				return false, err
			}
		}
		var evidence replayEvidence
		var agrees bool
		if !t.Run(fmt.Sprintf("trial-%d", len(attempts)), func(t *testing.T) { evidence, agrees = replayMatrix(t, packaged, live, binaries, original) }) {
			return false, fmt.Errorf("replay setup or execution failed")
		}
		attempts = append(attempts, evidence)
		return agrees, nil
	})
	if out != "" {
		var reducedSHA string
		if reduced != nil {
			reducedSHA = digest(reduced)
			if _, err := WriteBundle(out, reduced); err != nil {
				t.Fatal(err)
			}
		}
		writeReport(t, out, "consumer-reduction.json", struct {
			Live            []livePair       `json:"live"`
			Contract        string           `json:"contractSHA256"`
			Reduced         string           `json:"reducedBundleSHA256"`
			ProvenanceIndex string           `json:"captureProvenanceIndex,omitempty"`
			Trials          []ReductionTrial `json:"trials"`
			Replays         []replayEvidence `json:"replays"`
		}{live, digest(contractBytes), reducedSHA, provenanceIndex, trials, attempts})
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(trials) != 3 || !trials[0].Verified || trials[1].Field != "scannedCount" || !trials[1].Verified || trials[2].Field != "nextCursor" || trials[2].Verified || digest(reduced) != trials[1].Digest {
		t.Fatalf("unexpected reduction: %+v", trials)
	}
	// The separate accepted trial may omit the scan count, with every other
	// observed response field and cursor unchanged.
	for i, original := range attempts[0].pages {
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
		if err := compareCatalogPages(expected, attempts[1].pages[i]); err != nil {
			t.Fatalf("%s scan-count reduction: %v", catalogVariants[i], err)
		}
	}

	// Removing the cursor is schema-valid but prevents the two healthy clients
	// reaching B. The original Storefront still returns its observed empty list.
	broken := attempts[2]
	if len(broken.SchemaErrors) != 0 {
		t.Fatal(broken.SchemaErrors)
	}
	for _, cell := range broken.Cells {
		shouldAgree := cell.Provider == "baseline" || cell.Consumer == "storefront-original"
		if cell.Error != "" || cell.Agrees != shouldAgree || (!shouldAgree && (len(cell.Output.ItemIDs) != 0 || len(cell.Output.RequestedCursors) != 1)) {
			t.Fatalf("unexpected negative control: %+v", cell)
		}
	}
	if out != "" && os.Getenv("RV_REVISION") != "" {
		publishCase(t, out, paginationCase{os.Getenv("RV_REVISION"), digest(reduced), live}, attempts[1])
	}
}
