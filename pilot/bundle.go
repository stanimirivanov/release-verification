package pilot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"

	"github.com/santhosh-tekuri/jsonschema/v6"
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

const (
	catalogScenario     = "catalog pagination / category=selected"
	maxBundleMemberSize = 1 << 20
)

var catalogVariants = [2]string{"baseline", "candidate"}

type bundleManifest struct {
	Version  int            `json:"version"`
	Scenario string         `json:"scenario"`
	Contract string         `json:"contractSHA256"`
	Sources  []bundleSource `json:"sources"`
}

type bundleSource struct {
	Variant     string `json:"variant"`
	ProviderSHA string `json:"providerSHA256"`
	Origin      string `json:"origin,omitempty"` // Legacy v1 description.
	HAR         string `json:"har"`
	HARSHA      string `json:"harSHA256,omitempty"`
	Capture     string `json:"capture,omitempty"`
	CaptureSHA  string `json:"captureSHA256,omitempty"`
}

type bundleFile struct {
	name string
	data []byte
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func validDigest(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == sha256.Size
}

// PackageCatalog produces one archive from the two provider evidence files.
// The contract and dispatcher are trusted, versioned inputs from this build.
func PackageCatalog(baseline, candidate Capture) ([]byte, error) {
	return packageCatalog(baseline, candidate, fieldSelection{})
}

// packageCatalog applies a trial deletion to response bodies after validating
// the original capture. Requests and capture provenance always stay intact.
func packageCatalog(baseline, candidate Capture, omit fieldSelection) ([]byte, error) {
	manifest := bundleManifest{Version: 2, Scenario: catalogScenario, Contract: digest(contractBytes)}
	files := []bundleFile{{"catalog.openapi.yaml", contractBytes}, {"replay-metadata.yaml", dispatchBytes}}
	for i, c := range []Capture{baseline, candidate} {
		variant := catalogVariants[i]
		if c.Variant != variant || c.Contract != manifest.Contract || !validDigest(c.Build) {
			return nil, fmt.Errorf("invalid build, variant or contract identity in %s capture", variant)
		}
		trace, err := sanitizeExchanges(c.Exchanges)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", variant, err)
		}
		c.Exchanges = trace
		source, err := json.Marshal(c)
		if err != nil {
			return nil, err
		}
		har, err := catalogHAR(c.Exchanges, omit)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", variant, err)
		}
		manifest.Sources = append(manifest.Sources, bundleSource{
			Variant: variant, ProviderSHA: c.Build,
			HAR: variant + ".har", HARSHA: digest(har),
			Capture: variant + "-source.json", CaptureSHA: digest(source),
		})
		mapped := manifest.Sources[i]
		files = append(files, bundleFile{mapped.HAR, har}, bundleFile{mapped.Capture, source})
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	files = append(files, bundleFile{"manifest.json", data})
	return writeBundleArchive(files)
}

func writeBundleArchive(files []bundleFile) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, file := range files {
		if len(file.data) > maxBundleMemberSize {
			return nil, fmt.Errorf("archive member %q exceeds %d bytes", file.name, maxBundleMemberSize)
		}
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
	if err := writeArtifact(name, data); err != nil {
		return "", err
	}
	return name, nil
}

func writeArtifact(name string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), name)
}

const canonicalCatalogURL = "https://catalog.invalid/items?category=selected"

// sanitizeExchanges preserves the allowed response fields before reduction,
// with a fixed host and one substitute cursor.
func sanitizeExchanges(trace []Exchange) ([]Exchange, error) {
	if len(trace) < 1 || len(trace) > 2 {
		return nil, fmt.Errorf("expected one or two catalog pages")
	}
	clean := make([]Exchange, 0, len(trace))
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
		p, next, err := sanitizePage(x.Body)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i+1, err)
		}
		cursor = next
		if (cursor == "") != (i == len(trace)-1) {
			return nil, fmt.Errorf("incomplete or extra page at position %d", i+1)
		}
		body, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		exchange := Exchange{URL: canonicalCatalogURL, Status: x.Status, Body: body}
		if i == 1 {
			exchange.Cursor = "page-1"
			exchange.URL += "&cursor=page-1"
		}
		clean = append(clean, exchange)
	}
	return clean, nil
}

func catalogHAR(trace []Exchange, omit fieldSelection) ([]byte, error) {
	var entries []map[string]any
	for i, x := range trace {
		body := x.Body
		if omit.scannedCount || omit.nextCursor {
			var p map[string]json.RawMessage
			if err := json.Unmarshal(body, &p); err != nil {
				return nil, err
			}
			if omit.scannedCount {
				delete(p, "scannedCount")
			}
			if omit.nextCursor {
				delete(p, "nextCursor")
			}
			var err error
			body, err = json.Marshal(p)
			if err != nil {
				return nil, err
			}
		}
		query := []map[string]string{{"name": "category", "value": "selected"}}
		if x.Cursor != "" {
			query = append(query, map[string]string{"name": "cursor", "value": "page-1"})
		}
		empty := []string{}
		entries = append(entries, map[string]any{
			"startedDateTime": fmt.Sprintf("2000-01-01T00:00:0%dZ", i), "time": 0, "timings": map[string]int{"send": 0, "wait": 0, "receive": 0}, "cache": map[string]any{},
			"request":  map[string]any{"method": "GET", "url": x.URL, "httpVersion": "HTTP/1.1", "headers": empty, "cookies": empty, "queryString": query, "headersSize": -1, "bodySize": 0},
			"response": map[string]any{"status": x.Status, "statusText": "OK", "httpVersion": "HTTP/1.1", "headers": []map[string]string{{"name": "Content-Type", "value": "application/json"}}, "cookies": empty, "redirectURL": "", "headersSize": -1, "bodySize": len(body), "content": map[string]any{"size": len(body), "mimeType": "application/json", "text": string(body)}},
		})
	}
	return json.MarshalIndent(map[string]any{"log": map[string]any{"version": "1.2", "creator": map[string]string{"name": "release-verification", "version": "1"}, "comment": "microcksId: Catalog:1.0.0", "entries": entries}}, "", "  ")
}

// sanitizePage validates the original response with exact JSON field names,
// then retains the public pagination fields and the synthetic scan count.
func sanitizePage(body []byte) (map[string]any, string, error) {
	value, err := decodeCatalogPage(body)
	if err != nil {
		return nil, "", fmt.Errorf("invalid catalog response JSON: %w", err)
	}
	schema, err := catalogResponseSchema()
	if err != nil {
		return nil, "", err
	}
	if err := schema.Validate(value); err != nil {
		return nil, "", fmt.Errorf("catalog response does not satisfy the contract: %w", err)
	}
	original := value.(map[string]any)
	// Only the synthetic catalog's matching item identifier may leave the capture.
	for _, id := range original["items"].([]any) {
		if id != "B" {
			return nil, "", fmt.Errorf("unexpected item identifier")
		}
	}
	sanitized := map[string]any{"items": original["items"]}
	var cursor string
	if next, ok := original["nextCursor"]; ok {
		cursor = next.(string)
		sanitized["nextCursor"] = ""
		if cursor != "" {
			sanitized["nextCursor"] = "page-1"
		}
	}
	if count, ok := original["scannedCount"]; ok {
		if count != nil {
			n, ok := count.(json.Number)
			if !ok {
				return nil, "", fmt.Errorf("invalid scan count")
			}
			count, err = n.Int64()
			if err != nil {
				return nil, "", fmt.Errorf("invalid scan count")
			}
		}
		sanitized["scannedCount"] = count
	}
	return sanitized, cursor, nil
}

// compareCatalogPages compares the complete sanitized response and the
// request cursor on each page. The caller supplies the normalized source.
func compareCatalogPages(expected, replay []Exchange) error {
	if len(replay) != len(expected) {
		return fmt.Errorf("replay returned %d pages, expected %d", len(replay), len(expected))
	}
	for i, got := range replay {
		want := expected[i]
		gotPage, err := decodeCatalogPage(got.Body)
		if err != nil {
			return fmt.Errorf("invalid replay page %d: %w", i+1, err)
		}
		wantPage, err := decodeCatalogPage(want.Body)
		if err != nil {
			return fmt.Errorf("invalid source page %d: %w", i+1, err)
		}
		if got.Status != want.Status || got.Cursor != want.Cursor || !reflect.DeepEqual(gotPage, wantPage) {
			return fmt.Errorf("replay page %d differs from sanitized source", i+1)
		}
	}
	return nil
}

// Validate the full JSON value before converting objects to maps. The schema
// decoder preserves number precision but would silently merge duplicate names.
func decodeCatalogPage(body []byte) (any, error) {
	if _, err := jsontext.NewDecoder(bytes.NewReader(body)).ReadValue(); err != nil {
		return nil, err
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(body))
}
