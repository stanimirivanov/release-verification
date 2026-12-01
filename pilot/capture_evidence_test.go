package pilot

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The synthetic provider captures stay in the producer's run directory. Store
// bodies as bytes so the evidence preserves exactly what Observe read.
type rawCaptureExchange struct {
	URL    string `json:"url"`
	Cursor string `json:"cursor"`
	Status int    `json:"status"`
	Body   []byte `json:"bodyBase64"`
}

type rawCaptureReference struct {
	Variant    string `json:"variant"`
	Raw        string `json:"rawCapture"`
	RawSHA     string `json:"rawCaptureSHA256"`
	Capture    string `json:"capture"`
	CaptureSHA string `json:"captureSHA256"`
}

// retainComparisonCaptures publishes the mutable latest index only after the
// raw captures and the run's digest-addressed index are complete.
func retainComparisonCaptures(out string, captures [2]Capture, bundle *catalogBundle) (string, error) {
	indices := filepath.Join("capture-provenance", bundle.sha)
	for _, dir := range []string{"captures", indices} {
		if err := os.MkdirAll(filepath.Join(out, dir), 0700); err != nil {
			return "", err
		}
	}
	var references []rawCaptureReference
	for i, capture := range captures {
		raw := struct {
			Variant   string               `json:"variant"`
			Build     string               `json:"providerSHA256"`
			Contract  string               `json:"contractSHA256"`
			Exchanges []rawCaptureExchange `json:"exchanges"`
		}{Variant: capture.Variant, Build: capture.Build, Contract: capture.Contract}
		for _, x := range capture.Exchanges {
			raw.Exchanges = append(raw.Exchanges, rawCaptureExchange{URL: x.URL, Cursor: x.Cursor, Status: x.Status, Body: x.Body})
		}
		data, err := json.MarshalIndent(raw, "", "  ")
		if err != nil {
			return "", err
		}
		data = append(data, '\n')
		sha := digest(data)
		name := filepath.Join("captures", sha+".json")
		if err := writeArtifact(filepath.Join(out, name), data); err != nil {
			return "", err
		}
		source := bundle.manifest.Sources[i]
		references = append(references, rawCaptureReference{
			Variant: capture.Variant, Raw: filepath.ToSlash(name), RawSHA: sha,
			Capture: source.Capture, CaptureSHA: source.CaptureSHA,
		})
	}
	data, err := json.MarshalIndent(references, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	name := filepath.Join(indices, digest(data)+".json")
	if err := writeArtifact(filepath.Join(out, name), data); err != nil {
		return "", err
	}
	if err := writeArtifact(filepath.Join(out, "capture-provenance.json"), data); err != nil {
		return "", err
	}
	return filepath.ToSlash(name), nil
}

func TestComparisonCaptureEvidenceSurvivesEquivalentRuns(t *testing.T) {
	out := t.TempDir()
	captures := catalogCaptures()
	archive, err := PackageCatalog(captures[0], captures[1])
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := readCatalogBundle(archive)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	firstPath, err := retainComparisonCaptures(out, captures, bundle)
	if err != nil {
		t.Fatal(err)
	}
	firstIndex := read("capture-provenance.json")
	var first []rawCaptureReference
	if err := json.Unmarshal(firstIndex, &first); err != nil {
		t.Fatal(err)
	}
	originalRaw := read(first[0].Raw)
	captures[0].Exchanges[0].URL = "http://localhost:3333/items?category=selected"
	captures[0].Exchanges[0].Body = []byte(`{ "items": ["B"], "scannedCount": 2 }`)
	again, err := PackageCatalog(captures[0], captures[1])
	if err != nil || !bytes.Equal(archive, again) {
		t.Fatalf("equivalent run changed the archive: %v", err)
	}
	secondPath, err := retainComparisonCaptures(out, captures, bundle)
	if err != nil {
		t.Fatal(err)
	}
	currentIndex := read("capture-provenance.json")
	if firstPath == secondPath || bytes.Equal(firstIndex, currentIndex) {
		t.Fatal("equivalent runs did not retain distinct raw identities")
	}
	if want := filepath.Join("capture-provenance", digest(archive), digest(firstIndex)+".json"); filepath.FromSlash(firstPath) != want {
		t.Fatalf("first index path %q, want %q", firstPath, want)
	}
	if got := read(firstPath); !bytes.Equal(got, firstIndex) {
		t.Fatal("first provenance index changed after repeat")
	}
	if got := read(first[0].Raw); !bytes.Equal(got, originalRaw) || digest(got) != first[0].RawSHA {
		t.Fatal("first raw capture changed after repeat")
	}
}
