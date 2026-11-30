package replay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishedCaseReplay(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	runner := []byte("#!/bin/sh\nprintf '%s' '{\"baseline\":{\"outcome\":\"passed\",\"output\":{\"emailDelivered\":true}},\"candidate\":{\"outcome\":\"failed\",\"output\":{\"emailDelivered\":false}}}'\n")
	bundle := []byte(`{"opaque":"runner-owned inputs"}`)
	pin := strings.Repeat("b", 64)
	ref := Reference{
		Repository: "example/host", Commit: pin[:40], BundleSHA: SHA256(bundle), RunnerSHA: SHA256(runner),
		ObservationSHA: (Pair{Observation{"passed", map[string]any{"emailDelivered": true}}, Observation{"failed", map[string]any{"emailDelivered": false}}}).ObservationDigest(),
		Assessment:     pin, LiveFinding: "newly exposed failure",
	}
	if err := os.WriteFile(path("runner"), runner, 0700); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, want string }{{"verified", "agreed"}, {"wrong digest", "unavailable"}, {"wrong runner", "unavailable"}, {"disagreement", "disagreed"}} {
		t.Run(test.name, func(t *testing.T) {
			published := ref
			switch test.name {
			case "wrong digest":
				published.BundleSHA = pin
			case "wrong runner":
				published.RunnerSHA = pin
			case "disagreement":
				published.ObservationSHA = pin
			}
			raw, _ := json.Marshal(published)
			for name, data := range map[string][]byte{"reference": raw, "bundle": bundle} {
				if err := os.WriteFile(path(name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			err := Run([]string{"--reference", path("reference"), "--bundle", path("bundle"), "--runner", path("runner"), "--out", path("result")})
			if (err == nil) != (test.want == "agreed") {
				t.Fatalf("unexpected replay error: %v", err)
			}
			result, err := os.ReadFile(path("result"))
			if err != nil {
				t.Fatal(err)
			}
			var status map[string]any
			if err := json.Unmarshal(result, &status); err != nil {
				t.Fatal(err)
			}
			if status["replayAgreement"] != test.want || status["assessmentRevision"] != pin || status["liveFinding"] != ref.LiveFinding {
				t.Fatalf("unexpected replay report: %s", result)
			}
		})
	}
}
