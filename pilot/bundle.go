package pilot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

//go:embed catalog.openapi.yaml
var contractBytes []byte

//go:embed replay-metadata.yaml
var dispatchBytes []byte

// Capture reads the fields needed from the reference client's provider evidence.
type Capture struct {
	Variant   string     `json:"variant"`
	Build     string     `json:"providerSHA256"`
	Contract  string     `json:"contractSHA256"`
	Exchanges []Exchange `json:"exchanges"`
}

type bundleSource struct {
	Variant     string `json:"variant"`
	ProviderSHA string `json:"providerSHA256"`
	Origin      string `json:"origin"`
	HAR         string `json:"har"`
}

type bundleFile struct {
	name string
	data []byte
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// PackageCatalog produces one archive from the two provider evidence files.
// The contract and dispatcher are trusted, versioned inputs from this build.
func PackageCatalog(baseline, candidate Capture) ([]byte, error) {
	return packageCatalog(baseline, candidate, fieldSelection{})
}

// packageCatalog applies a trial deletion to response bodies after validating
// the original capture. Requests and capture provenance always stay intact.
func packageCatalog(baseline, candidate Capture, omit fieldSelection) ([]byte, error) {
	manifest := struct {
		Version  int            `json:"version"`
		Scenario string         `json:"scenario"`
		Contract string         `json:"contractSHA256"`
		Sources  []bundleSource `json:"sources"`
	}{Version: 1, Scenario: "catalog pagination / category=selected", Contract: digest(contractBytes)}
	files := []bundleFile{{"catalog.openapi.yaml", contractBytes}, {"replay-metadata.yaml", dispatchBytes}}
	for i, c := range []Capture{baseline, candidate} {
		variant := []string{"baseline", "candidate"}[i]
		build, err := hex.DecodeString(c.Build)
		if c.Variant != variant || c.Contract != manifest.Contract || err != nil || len(build) != sha256.Size {
			return nil, fmt.Errorf("invalid build, variant or contract identity in %s capture", variant)
		}
		har, err := catalogHAR(c.Exchanges, omit)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", variant, err)
		}
		name := variant + ".har"
		files = append(files, bundleFile{name, har})
		manifest.Sources = append(manifest.Sources, bundleSource{variant, c.Build, "live reference client / " + variant + ".json", name})
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	files = append(files, bundleFile{"manifest.json", data})
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, file := range files {
		h := tar.Header{Name: file.name, Size: int64(len(file.data)), Mode: 0644, Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(&h); err != nil {
			return nil, err
		}
		if _, err := tw.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteBundle publishes only complete archives, including for concurrent callers.
func WriteBundle(dir string, data []byte) (string, error) {
	name := filepath.Join(dir, digest(data)+".tar.gz")
	tmp, err := os.CreateTemp(dir, ".catalog-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return name, os.Rename(tmp.Name(), name)
}

func sanitizeHAR(trace []Exchange) ([]byte, error) {
	return catalogHAR(trace, fieldSelection{})
}

func catalogHAR(trace []Exchange, omit fieldSelection) ([]byte, error) {
	if len(trace) < 1 || len(trace) > 2 {
		return nil, fmt.Errorf("expected one or two catalog pages")
	}
	var entries []map[string]any
	cursor := ""
	for i, x := range trace {
		u, err := url.Parse(x.URL)
		if err != nil || u.Path != "/items" || x.Status != 200 {
			return nil, fmt.Errorf("invalid catalog exchange at page %d", i+1)
		}
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(q["category"]) != 1 || q.Get("category") != "selected" || len(q["cursor"]) > 1 || q.Get("cursor") != cursor || x.Cursor != cursor {
			return nil, fmt.Errorf("unexpected query or broken cursor link at page %d", i+1)
		}
		var p struct {
			page
			Scanned *int `json:"scannedCount,omitempty"`
		}
		if err := json.Unmarshal(x.Body, &p); err != nil || p.Items == nil {
			return nil, fmt.Errorf("invalid items at page %d", i+1)
		}
		// Only the synthetic catalog's matching item identifier may leave the capture.
		for _, id := range p.Items {
			if id != "B" {
				return nil, fmt.Errorf("unexpected item identifier at page %d", i+1)
			}
		}
		cursor = p.Next
		if (cursor == "") != (i == len(trace)-1) {
			return nil, fmt.Errorf("incomplete or extra page at position %d", i+1)
		}
		if cursor != "" {
			p.Next = "page-1"
		}
		if omit.scannedCount {
			p.Scanned = nil
		}
		if omit.nextCursor {
			p.Next = ""
		}
		body, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		query := []map[string]string{{"name": "category", "value": "selected"}}
		path := "https://catalog.invalid/items?category=selected"
		if i == 1 {
			path += "&cursor=page-1"
			query = append(query, map[string]string{"name": "cursor", "value": "page-1"})
		}
		empty := []string{}
		entries = append(entries, map[string]any{
			"startedDateTime": fmt.Sprintf("2000-01-01T00:00:0%dZ", i), "time": 0, "timings": map[string]int{"send": 0, "wait": 0, "receive": 0}, "cache": map[string]any{},
			"request":  map[string]any{"method": "GET", "url": path, "httpVersion": "HTTP/1.1", "headers": empty, "cookies": empty, "queryString": query, "headersSize": -1, "bodySize": 0},
			"response": map[string]any{"status": x.Status, "statusText": "OK", "httpVersion": "HTTP/1.1", "headers": []map[string]string{{"name": "Content-Type", "value": "application/json"}}, "cookies": empty, "redirectURL": "", "headersSize": -1, "bodySize": len(body), "content": map[string]any{"size": len(body), "mimeType": "application/json", "text": string(body)}},
		})
	}
	return json.MarshalIndent(map[string]any{"log": map[string]any{"version": "1.2", "creator": map[string]string{"name": "release-verification", "version": "1"}, "comment": "microcksId: Catalog:1.0.0", "entries": entries}}, "", "  ")
}
