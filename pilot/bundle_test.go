package pilot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestSanitizedHAR(t *testing.T) {
	token := "SECRET"
	trace := []Exchange{
		{URL: "https://user:SECRET@private.example/items?category=selected&auth=SECRET", Status: 200, Body: json.RawMessage(`{"items":[],"nextCursor":"SECRET","private":"SECRET"}`)},
		{URL: "https://private.example/items?category=selected&cursor=SECRET", Cursor: token, Status: 200, Body: json.RawMessage(`{"items":["B"],"private":"SECRET"}`)},
	}
	captures := catalogCaptures()
	captures[1].Exchanges = trace
	bundle, err := PackageCatalog(captures[0], captures[1])
	if err != nil {
		t.Fatal(err)
	}
	har := testBundleMembers(t, bundle)["candidate.har"]
	if bytes.Contains(har, []byte(token)) || bytes.Contains(har, []byte("private.example")) || strings.Count(string(har), "page-1") < 2 {
		t.Fatalf("bad sanitization: %s", har)
	}
	trace[1].Cursor = "different"
	if _, err := PackageCatalog(captures[0], captures[1]); err == nil {
		t.Fatal("accepted disconnected cursor")
	}
}

func catalogCaptures() [2]Capture {
	makeCapture := func(variant, build string, exchanges ...Exchange) Capture {
		return Capture{Variant: variant, Build: strings.Repeat(build, 64), Contract: digest(contractBytes), Exchanges: exchanges}
	}
	return [2]Capture{
		makeCapture("baseline", "a", Exchange{
			URL: "http://localhost:1111/items?category=selected", Status: 200,
			Body: json.RawMessage(`{"items":["B"],"scannedCount":2}`),
		}),
		makeCapture("candidate", "b", Exchange{
			URL: "http://localhost:2222/items?category=selected", Status: 200,
			Body: json.RawMessage(`{"items":[],"nextCursor":"C","scannedCount":1}`),
		}, Exchange{
			URL: "http://localhost:2222/items?category=selected&cursor=C", Cursor: "C", Status: 200,
			Body: json.RawMessage(`{"items":["B"],"scannedCount":1}`),
		}),
	}
}

func TestPackageCatalogValidatesOriginalResponse(t *testing.T) {
	for _, tc := range []struct {
		name, body, sanitized string
	}{
		{"absent cursor", `{"items":["B"]}`, `{"items":["B"]}`},
		{"empty string cursor", `{"items":["B"],"nextCursor":""}`, `{"items":["B"],"nextCursor":""}`},
		{"null cursor", `{"items":["B"],"nextCursor":null}`, ""},
		{"duplicate response field", `{"items":["unexpected"],"items":["B"]}`, ""},
		{"escaped duplicate nested response field", `{"items":["B"],"extra":{"n":1,"\u006e":2}}`, ""},
		{"mis-cased required key", `{"Items":["B"]}`, ""},
		{"unrelated fields", `{"items":["B"],"NextCursor":42,"private":"secret"}`, `{"items":["B"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captures := catalogCaptures()
			captures[0].Exchanges[0].Body = json.RawMessage(tc.body)
			archive, err := PackageCatalog(captures[0], captures[1])
			if tc.sanitized == "" {
				if err == nil {
					t.Fatal("invalid original response was accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var captured Capture
			if err := json.Unmarshal(testBundleMembers(t, archive)["baseline-source.json"], &captured); err != nil {
				t.Fatal(err)
			}
			if got := string(captured.Exchanges[0].Body); got != tc.sanitized {
				t.Fatalf("sanitized response = %s, want %s", got, tc.sanitized)
			}
		})
	}
}

func testBundleMembers(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		files[h.Name], err = io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackageCatalogRetainsSanitizedSources(t *testing.T) {
	original := catalogCaptures()
	bundle, err := PackageCatalog(original[0], original[1])
	if err != nil {
		t.Fatal(err)
	}
	equivalent := catalogCaptures()
	equivalent[0].Exchanges[0].URL = "http://secret-user:secret-password@localhost:3333/items?category=selected&secret=secret-token"
	equivalent[0].Exchanges[0].Body = json.RawMessage(`{ "scannedCount": 2, "items": ["B"], "private": "secret-body" }`)
	equivalent[1].Exchanges[0].Body = json.RawMessage(`{"items":[],"nextCursor":"secret-cursor","scannedCount":1}`)
	equivalent[1].Exchanges[1].URL = "http://localhost:2222/items?category=selected&cursor=secret-cursor"
	equivalent[1].Exchanges[1].Cursor = "secret-cursor"
	repeated, err := PackageCatalog(equivalent[0], equivalent[1])
	if err != nil || !bytes.Equal(bundle, repeated) {
		t.Fatalf("equivalent exchanges changed the archive: %v", err)
	}

	files := testBundleMembers(t, bundle)
	var manifest struct {
		Version int
		Sources []struct {
			Capture       string
			CaptureSHA256 string
			HAR           string
			HARSHA256     string
		}
	}
	if err := json.Unmarshal(files["manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != 2 || len(manifest.Sources) != 2 {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	for i, source := range manifest.Sources {
		raw := files[source.Capture]
		if source.CaptureSHA256 != digest(raw) || source.HARSHA256 != digest(files[source.HAR]) {
			t.Fatalf("unbound source: %+v", source)
		}
		var captured Capture
		if err := json.Unmarshal(raw, &captured); err != nil {
			t.Fatal(err)
		}
		if captured.Variant != original[i].Variant || captured.Build != original[i].Build || captured.Contract != original[i].Contract {
			t.Fatalf("unexpected source identity: %+v", captured)
		}
		count := []byte(`"scannedCount":1`)
		if captured.Variant == "baseline" {
			count = []byte(`"scannedCount":2`)
		}
		for _, x := range captured.Exchanges {
			if !strings.HasPrefix(x.URL, "https://catalog.invalid/items?category=selected") || !bytes.Contains(x.Body, count) {
				t.Fatalf("unexpected sanitized source: %+v", x)
			}
		}
	}
}

func TestReadCatalogBundleValidatesManifest(t *testing.T) {
	captures := catalogCaptures()
	bundle, err := PackageCatalog(captures[0], captures[1])
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		change       func(*bundleManifest, map[string][]byte)
		manifestJSON func([]byte) []byte
		valid        bool
	}{
		{name: "intact", valid: true},
		{name: "v1 archive", valid: true, change: useLegacyManifest},
		{name: "unsupported version", change: func(m *bundleManifest, _ map[string][]byte) { m.Version = 9 }},
		{name: "wrong scenario", change: func(m *bundleManifest, _ map[string][]byte) { m.Scenario = "different" }},
		{name: "wrong contract digest", change: func(m *bundleManifest, _ map[string][]byte) { m.Contract = strings.Repeat("a", 64) }},
		{name: "wrong source identity", change: func(m *bundleManifest, _ map[string][]byte) {
			m.Sources[0].ProviderSHA = strings.Repeat("b", 64)
		}},
		{name: "swapped HAR assignment", change: func(m *bundleManifest, _ map[string][]byte) {
			m.Sources[0].HAR, m.Sources[1].HAR = m.Sources[1].HAR, m.Sources[0].HAR
		}},
		{name: "swapped HAR bytes", change: func(_ *bundleManifest, files map[string][]byte) {
			files["baseline.har"], files["candidate.har"] = files["candidate.har"], files["baseline.har"]
		}},
		{name: "swapped HAR bytes with updated digests", change: func(m *bundleManifest, files map[string][]byte) {
			files["baseline.har"], files["candidate.har"] = files["candidate.har"], files["baseline.har"]
			for i := range m.Sources {
				source := &m.Sources[i]
				source.HARSHA = digest(files[source.HAR])
			}
		}},
		{name: "different reductions on each side", change: func(m *bundleManifest, files map[string][]byte) {
			reduced, err := packageCatalog(captures[0], captures[1], fieldSelection{scannedCount: true})
			if err != nil {
				t.Fatal(err)
			}
			files["candidate.har"] = testBundleMembers(t, reduced)["candidate.har"]
			m.Sources[1].HARSHA = digest(files["candidate.har"])
		}},
		{name: "duplicate manifest version", manifestJSON: func(data []byte) []byte {
			return bytes.Replace(data, []byte(`"version":2`), []byte(`"version":1,"version":2`), 1)
		}},
		{name: "duplicate manifest source field", manifestJSON: func(data []byte) []byte {
			return bytes.Replace(data, []byte(`"variant":"candidate"`), []byte(`"variant":"baseline","varia\u006et":"candidate"`), 1)
		}},
		{name: "case alias for manifest source field", manifestJSON: func(data []byte) []byte {
			return bytes.Replace(data, []byte(`"variant":"candidate"`), []byte(`"Variant":"baseline","variant":"candidate"`), 1)
		}},
		{name: "missing source", change: func(m *bundleManifest, files map[string][]byte) { delete(files, m.Sources[0].Capture) }},
		{name: "wrong source digest", change: func(m *bundleManifest, _ map[string][]byte) {
			m.Sources[0].CaptureSHA = strings.Repeat("a", 64)
		}},
		{name: "extra member", change: func(_ *bundleManifest, files map[string][]byte) { files["other"] = []byte("extra") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := testBundleMembers(t, bundle)
			var manifest bundleManifest
			if err := json.Unmarshal(files["manifest.json"], &manifest); err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				tc.change(&manifest, files)
			}
			files["manifest.json"], err = json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if tc.manifestJSON != nil {
				files["manifest.json"] = tc.manifestJSON(files["manifest.json"])
			}
			var members []bundleFile
			for name, data := range files {
				members = append(members, bundleFile{name, data})
			}
			archive, err := writeBundleArchive(members)
			if err != nil {
				t.Fatal(err)
			}
			got, err := readCatalogBundle(archive)
			if (err == nil) != tc.valid {
				t.Fatalf("valid = %v, got %v", tc.valid, err)
			}
			if tc.valid && got.manifest.Version != manifest.Version {
				t.Fatalf("got manifest version %d, want %d", got.manifest.Version, manifest.Version)
			}
		})
	}
}

func TestFullCatalogPageComparison(t *testing.T) {
	expected := []Exchange{{
		Status: 200, Body: json.RawMessage(`{"items":["B"],"scannedCount":2}`),
	}}
	for _, tc := range []struct {
		name, replay string
		agrees       bool
	}{
		{"same count", `{"scannedCount":2,"items":["B"]}`, true},
		{"changed count", `{"items":["B"],"scannedCount":1}`, false},
		{"missing count", `{"items":["B"]}`, false},
		{"extra field", `{"items":["B"],"scannedCount":2,"unexpected":true}`, false},
		{"extra empty cursor", `{"items":["B"],"scannedCount":2,"nextCursor":""}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replay := []Exchange{{Status: 200, Body: json.RawMessage(tc.replay)}}
			if err := compareCatalogPages(expected, replay); (err == nil) != tc.agrees {
				t.Fatalf("agrees = %v, got %v", tc.agrees, err)
			}
		})
	}
}

func TestPackageCatalogEnforcesReadableMemberSize(t *testing.T) {
	captures := catalogCaptures()
	captures[0].Exchanges[0].Body = []byte(`{"items":[` + strings.Repeat(`"B",`, 1<<18) + `"B"]}`)
	if _, err := PackageCatalog(captures[0], captures[1]); err == nil {
		t.Fatal("oversized bundle member was packaged")
	}
}

func TestReadCatalogBundleAcceptsEachReduction(t *testing.T) {
	captures := catalogCaptures()
	for _, omit := range []fieldSelection{{}, {scannedCount: true}, {nextCursor: true}, {scannedCount: true, nextCursor: true}} {
		archive, err := packageCatalog(captures[0], captures[1], omit)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := readCatalogBundle(archive); err != nil {
			t.Fatalf("reduction %+v did not reproduce: %v", omit, err)
		}
	}
}

func useLegacyManifest(m *bundleManifest, files map[string][]byte) {
	m.Version = 1
	for i := range m.Sources {
		source := &m.Sources[i]
		delete(files, source.Capture)
		source.Capture, source.CaptureSHA, source.HARSHA = "", "", ""
		source.Origin = "live reference client / " + source.Variant + ".json"
	}
}
