package pilot

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	microcks "microcks.io/testcontainers-go"
)

// Verify provenance before staging the files that Microcks will import.
func unpackPilot(t *testing.T, archive []byte) (string, *catalogBundle) {
	t.Helper()
	bundle, err := readCatalogBundle(archive)
	if err != nil {
		t.Fatalf("incomplete: %v", err)
	}
	dir := t.TempDir()
	names := []string{"catalog.openapi.yaml", "replay-metadata.yaml"}
	for _, source := range bundle.manifest.Sources {
		names = append(names, source.HAR)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), bundle.files[name], 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, bundle
}

func TestPackagedReplay(t *testing.T) {
	var captures [2]Capture
	for i, variant := range []string{"baseline", "candidate"} {
		t.Run("capture-"+variant, func(t *testing.T) {
			endpoint, build := startProvider(t, t.Context(), variant)
			trace, err := Observe(t.Context(), endpoint)
			if err != nil {
				t.Fatal(err)
			}
			assertSequence(t, variant, trace)
			captures[i] = Capture{variant, build, digest(contractBytes), trace}
		})
	}
	if t.Failed() {
		return
	}
	bundle, err := PackageCatalog(captures[0], captures[1])
	if err != nil {
		t.Fatal(err)
	}
	again, err := PackageCatalog(captures[0], captures[1])
	if err != nil || !bytes.Equal(bundle, again) || digest(bundle) != digest(again) {
		t.Fatal("bundle did not reproduce", err)
	}
	dir, packaged := unpackPilot(t, bundle)
	for i, capture := range packaged.captures {
		t.Run("replay-"+capture.Variant, func(t *testing.T) {
			ctx := t.Context()
			mc, err := microcks.Run(ctx, microcksImage, microcks.WithMainArtifact(filepath.Join(dir, "catalog.openapi.yaml")))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
				defer stop()
				if err := mc.Terminate(cleanup); err != nil {
					t.Error(err)
				}
			}()
			importSecondary := func(name string) {
				t.Helper()
				status, err := mc.ImportAsSecondaryArtifact(ctx, filepath.Join(dir, name))
				if err != nil || status != 201 {
					t.Fatalf("import %s: HTTP %d, %v", name, status, err)
				}
			}
			endpoint, err := mc.RestMockEndpoint(ctx, "Catalog", "1.0.0")
			if err != nil {
				t.Fatal(err)
			}
			checkUnmatched := func(query string) {
				t.Helper()
				resp, err := http.Get(endpoint + "/items?" + query)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				t.Logf("query %q HTTP %d", query, resp.StatusCode)
				data, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != 400 {
					t.Fatalf("unmatched query %s: HTTP %d %s %v", query, resp.StatusCode, data, err)
				}
			}
			har := packaged.manifest.Sources[i].HAR
			// A secondary artifact for another service may be ignored by Microcks.
			good, err := os.ReadFile(filepath.Join(dir, har))
			if err != nil {
				t.Fatal(err)
			}
			wrong := bytes.Replace(good, []byte("Catalog:1.0.0"), []byte("Catalog:9.0.0"), 1)
			wrongPath := filepath.Join(dir, "wrong-version.har")
			if err := os.WriteFile(wrongPath, wrong, 0600); err != nil {
				t.Fatal(err)
			}
			status, importErr := mc.ImportAsSecondaryArtifact(ctx, wrongPath)
			t.Logf("wrong-version import HTTP %d (%v)", status, importErr)
			importSecondary("replay-metadata.yaml")
			checkUnmatched("category=selected")
			importSecondary(har)
			importSecondary("replay-metadata.yaml")
			replay, err := Observe(ctx, endpoint)
			if err != nil {
				t.Fatal(err)
			}
			if err := compareCatalogPages(capture.Exchanges, replay); err != nil {
				t.Fatal(err)
			}
			for _, r := range replay {
				t.Logf("cursor %q HTTP %d %s", r.Cursor, r.Status, r.Body)
			}
			checkUnmatched("category=selected&cursor=unknown")
			checkUnmatched("category=selected&cursor=C")
			if capture.Variant == "baseline" {
				checkUnmatched("category=selected&cursor=page-1")
			}
		})
	}
	if !t.Failed() {
		if out := os.Getenv("RV_EVIDENCE_DIR"); out != "" {
			if err := os.MkdirAll(out, 0755); err != nil {
				t.Fatal(err)
			}
			path, err := WriteBundle(out, bundle)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("verified bundle %s", path)
		}
	}
}
