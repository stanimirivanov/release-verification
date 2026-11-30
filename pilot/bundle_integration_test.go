package pilot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	microcks "microcks.io/testcontainers-go"
)

// Import only members of the archive under test into the simulator.
func unpackPilot(t *testing.T, archive []byte) string {
	t.Helper()
	dir := t.TempDir()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	names := []string{"catalog.openapi.yaml", "replay-metadata.yaml", "baseline.har", "candidate.har", "manifest.json"}
	for _, name := range names {
		h, err := tr.Next()
		if err != nil || h.Name != name || h.Typeflag != tar.TypeReg || h.Size > 1<<20 {
			t.Fatalf("expected archive member %s: %v", name, err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		// The published pilot executes only the versioned contract and dispatcher.
		if (name == "replay-metadata.yaml" && !bytes.Equal(b, dispatchBytes)) || (name == "catalog.openapi.yaml" && !bytes.Equal(b, contractBytes)) {
			t.Fatalf("unexpected %s for this runner revision", name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatal("unexpected archive content")
	}
	return dir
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
	dir := unpackPilot(t, bundle)
	for _, capture := range captures {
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
			har := capture.Variant + ".har"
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
			if len(replay) != len(capture.Exchanges) {
				t.Fatalf("unexpected replay length %d", len(replay))
			}
			for i, r := range replay {
				var got, want page
				if err := json.Unmarshal(r.Body, &got); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(capture.Exchanges[i].Body, &want); err != nil {
					t.Fatal(err)
				}
				if want.Next != "" {
					want.Next = "page-1"
				}
				cursor := ""
				if i > 0 {
					cursor = "page-1"
				}
				if got.Items == nil || !slices.Equal(got.Items, want.Items) || got.Next != want.Next || r.Cursor != cursor || r.Status != capture.Exchanges[i].Status {
					t.Fatalf("page %d: %+v, expected %+v", i, got, want)
				}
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
