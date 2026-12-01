package replay

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDetectStagingProtocol(t *testing.T) {
	for _, test := range []struct {
		name, synopsis string
		multi          bool
		want           stagingProtocol
	}{
		{"prefer HTTP", "[--staging-verify | --staging-replay-endpoint URL]", false, stagingHTTP},
		{"support legacy verifier", "[--staging-verify]", false, stagingVerifiedBody},
		{"prefer multi-page HTTP", "[--staging-verify [--staging-pages N] | --staging-replay-endpoint URL [--staging-pages N]]", true, stagingHTTP},
		{"use multi-page legacy instead of single-page HTTP", "[--staging-verify [--staging-pages N] | --staging-replay-endpoint URL]", true, stagingVerifiedBody},
		{"require multi-page support", "[--staging-verify | --staging-replay-endpoint URL]", true, ""},
		{"require exact option", "[--staging-replay-endpoint-extra URL]", false, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := writeStagingTestRunner(t, fmt.Sprintf(`
[ "$#" -eq 1 ] && [ "$1" = --help ] || exit 1
printf 'usage: performance-catalog-pilot %%s\n' '%s' >&2
`, test.synopsis))
			got, err := detectStagingProtocol(t.Context(), runner, test.multi)
			if got != test.want || (err != nil) != (test.want == "") {
				t.Fatalf("got protocol %q and error %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestLegacyStagingReaderReceivesExactMicrocksBody(t *testing.T) {
	const body = "{ \"z\" : 1, \"a\" : 2 }\n"
	const query = "page=approved"
	simulation := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.EscapedPath() != "/example" || r.URL.RawQuery != query {
			t.Errorf("unexpected Microcks request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(simulation.Close)

	runner := writeStagingTestRunner(t, `
[ "$#" -eq 1 ] && [ "$1" = --staging-verify ] || exit 1
/bin/cat > input.json || exit 1
printf '%s\n' '{"observation":{"outcome":"passed","output":{"catalog":"accepted"}},"validationTimes":["2000-01-01T00:00:00Z","2000-01-01T00:00:01Z"]}'
`)
	times := []string{"2000-01-01T00:00:00Z", "2000-01-01T00:00:01Z"}
	match := requestMatch{Method: http.MethodGet, Path: "/example", RawQuery: query}
	observed, sha, err := replayStagingPage(t.Context(), stagingVerifiedBody, simulation.Client(),
		simulation.URL+match.Path, runner, match, body, times)
	if err != nil || observed.Observation.Outcome != "passed" ||
		!slices.Equal(observed.ValidationTimes, times) || sha != SHA256([]byte(body)) {
		t.Fatalf("replayed observation %+v, digest %q, error %v", observed, sha, err)
	}

	got, err := os.ReadFile(filepath.Join(filepath.Dir(runner), "input.json"))
	want := "{\"response\":" + body + ",\"validationTimes\":[\"2000-01-01T00:00:00Z\",\"2000-01-01T00:00:01Z\"]}"
	if err != nil || string(got) != want {
		t.Fatalf("replay fixture %q, want %q (%v)", got, want, err)
	}
}

// Keep these tests serial. A concurrent fork can briefly inherit a writable
// runner descriptor before exec closes it, causing an ETXTBSY launch failure.
func writeStagingTestRunner(t *testing.T, script string) string {
	t.Helper()
	runner := filepath.Join(t.TempDir(), "runner")
	if err := os.WriteFile(runner, []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	return runner
}
