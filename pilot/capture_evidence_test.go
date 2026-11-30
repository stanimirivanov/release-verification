package pilot

import (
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

func retainComparisonCaptures(t *testing.T, out string, captures [2]Capture, manifest bundleManifest) {
	t.Helper()
	dir := filepath.Join(out, "captures")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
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
		name := capture.Variant + ".json"
		writeReport(t, dir, name, raw)
		source := manifest.Sources[i]
		references = append(references, rawCaptureReference{
			Variant: capture.Variant, Raw: filepath.ToSlash(filepath.Join("captures", name)),
			RawSHA: fileDigest(t, filepath.Join(dir, name)), Capture: source.Capture, CaptureSHA: source.CaptureSHA,
		})
	}
	writeReport(t, out, "capture-provenance.json", references)
}
