package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
	microcks "microcks.io/testcontainers-go"
)

// The catalog response uses the JSON Schema object/array/string subset of
// OpenAPI 3.0. Compile that response directly from the bundled contract.
func responseSchema(t *testing.T, dir string) *jsonschema.Schema {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "catalog.openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	var node any = doc
	for _, key := range []string{"paths", "/items", "get", "responses", "200", "content", "application/json", "schema"} {
		obj, ok := node.(map[string]any)
		if !ok || obj[key] == nil {
			t.Fatalf("contract missing %q", key)
		}
		node = obj[key]
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("urn:catalog:schema", node); err != nil {
		t.Fatal(err)
	}
	schema, err := c.Compile("urn:catalog:schema")
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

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
	BundleSHA    string       `json:"bundleSHA256"`
	SchemaErrors []string     `json:"schemaErrors,omitempty"`
	Cells        []replayCell `json:"cells"`
}

func replayMatrix(t *testing.T, bundle []byte, live []livePair, binaries map[string]string) (replayEvidence, bool) {
	t.Helper()
	dir := unpackPilot(t, bundle)
	var manifest struct {
		Sources []bundleSource `json:"sources"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Sources) != 2 {
		t.Fatal("incomplete: missing capture provenance")
	}
	for _, p := range live {
		for i, source := range []liveAttempt{p.Baseline, p.Candidate} {
			capture := manifest.Sources[i]
			if capture.Variant != source.Provider || capture.ProviderSHA != source.ProviderSHA {
				t.Fatalf("incomplete: %s capture identity mismatch", source.Provider)
			}
		}
	}
	schema := responseSchema(t, dir)
	evidence := replayEvidence{BundleSHA: digest(bundle)}
	verified := true
	for _, variant := range []string{"baseline", "candidate"} {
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
			for _, name := range []string{variant + ".har", "replay-metadata.yaml"} {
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
	reduced, trials, err := ReduceCatalog(captures[0], captures[1], func(bundle []byte) (bool, error) {
		if out != "" && len(attempts) == 0 {
			if _, err := WriteBundle(out, bundle); err != nil {
				return false, err
			}
		}
		var evidence replayEvidence
		var agrees bool
		if !t.Run(fmt.Sprintf("trial-%d", len(attempts)), func(t *testing.T) { evidence, agrees = replayMatrix(t, bundle, live, binaries) }) {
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
			Live     []livePair       `json:"live"`
			Contract string           `json:"contractSHA256"`
			Reduced  string           `json:"reducedBundleSHA256"`
			Trials   []ReductionTrial `json:"trials"`
			Replays  []replayEvidence `json:"replays"`
		}{live, digest(contractBytes), reducedSHA, trials, attempts})
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(trials) != 3 || !trials[0].Verified || trials[1].Field != "scannedCount" || !trials[1].Verified || trials[2].Field != "nextCursor" || trials[2].Verified || digest(reduced) != trials[1].Digest {
		t.Fatalf("unexpected reduction: %+v", trials)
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
