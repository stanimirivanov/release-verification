package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const stagingCapture = "testdata/staging-single"

func TestStagingPackagePreservesCaptureAndMatching(t *testing.T) {
	har, err := os.ReadFile(filepath.Join(stagingCapture, "catalog.har"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "bundle.json")
	if err := run([]string{"package-staging", "--capture", stagingCapture, "--out", out}); err != nil {
		t.Fatal(err)
	}
	bundle, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		SanitizedHAR string
		Traversal    struct {
			HARSHA256         string
			ValidationTimes   []string
			ObservationSHA256 string
		}
		Matching struct {
			Method   string
			Path     string
			RawQuery *string
		}
	}
	if err := json.Unmarshal(bundle, &got); err != nil {
		t.Fatal(err)
	}
	if got.SanitizedHAR != string(har) || got.Traversal.HARSHA256 != fmt.Sprintf("%x", sha256.Sum256(har)) {
		t.Fatal("package did not preserve the source HAR bytes and digest")
	}
	capture, err := os.ReadFile(filepath.Join(stagingCapture, "traversal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var live struct{ ValidationTimes []string }
	if err := json.Unmarshal(capture, &live); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Traversal.ValidationTimes, live.ValidationTimes) || got.Traversal.ObservationSHA256 == "" {
		t.Fatal("package did not preserve ordered clock readings and observation identity")
	}
	if got.Matching.Method != "GET" || got.Matching.Path != "/v1/performance-catalog" ||
		got.Matching.RawQuery == nil || *got.Matching.RawQuery != "" {
		t.Fatalf("unexpected matching rule %+v", got.Matching)
	}
	if err := run([]string{"package-staging", "--capture", stagingCapture, "--out", out}); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(out)
	if err != nil || string(again) != string(bundle) {
		t.Fatalf("package did not reproduce byte-for-byte: %v", err)
	}
}

func TestStagingReplayRejectsWrongBundleDigest(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "bundle.json")
	if err := run([]string{"package-staging", "--capture", stagingCapture, "--out", bundle}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "report.json")
	err := run([]string{"replay-staging", "--bundle", bundle, "--sha256", strings.Repeat("0", 64),
		"--runner", filepath.Join(dir, "unused"), "--out", out})
	if err == nil || !strings.Contains(err.Error(), "bundle digest mismatch") {
		t.Fatalf("wanted bundle digest rejection, got %v", err)
	}
	var report struct{ Status, Stage string }
	readStagingJSON(t, out, &report)
	if report.Status != "incomplete" || report.Stage != "bundle identity" {
		t.Fatalf("unexpected report %+v", report)
	}
}

func TestStagingReplayThroughMicrocksAfterExpiry(t *testing.T) {
	capture, runner := os.Getenv("RV_STAGING_CAPTURE"), os.Getenv("RV_STAGING_READER")
	if capture == "" || runner == "" {
		t.Skip("requires a stopped staging traversal capture and its pinned Argus runner")
	}
	protocol := os.Getenv("RV_STAGING_PROTOCOL")
	if protocol == "" {
		protocol = "http"
	}
	dir := t.TempDir()
	bundle := filepath.Join(dir, "bundle.json")
	if err := run([]string{"package-staging", "--capture", capture, "--out", bundle}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	bundleSHA := fmt.Sprintf("%x", sha256.Sum256(data))
	out := filepath.Join(dir, "report.json")
	if err := run([]string{"replay-staging", "--bundle", bundle, "--sha256", bundleSHA, "--runner", runner, "--out", out}); err != nil {
		t.Fatal(err)
	}
	type snapshot struct{ GeneratedAt, ValidUntil string }
	var live struct {
		HARSHA256       string
		Snapshot        snapshot
		ValidationTimes []string
		Observation     json.RawMessage
	}
	readStagingJSON(t, filepath.Join(capture, "traversal.json"), &live)
	var report struct {
		Status            string
		ReplayAgreement   string
		ReplayProtocol    string
		AgreementBasis    string
		LiveOutcome       string
		BundleSHA256      string
		HARSHA256         string
		Snapshot          snapshot
		ValidationTimes   []string
		ReplayStartedAt   time.Time
		ResponseSHA256    string
		UnmatchedStatuses map[string]int
		Observation       json.RawMessage
	}
	readStagingJSON(t, out, &report)
	expiry, err := time.Parse(time.RFC3339Nano, live.Snapshot.ValidUntil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "verified" || report.ReplayAgreement != "agreed" || report.ReplayProtocol != protocol ||
		report.BundleSHA256 != bundleSHA || report.HARSHA256 != live.HARSHA256 ||
		report.Snapshot != live.Snapshot || !report.ReplayStartedAt.After(expiry) ||
		!reflect.DeepEqual(report.ValidationTimes, live.ValidationTimes) ||
		report.UnmatchedStatuses["unknownCursor"] != 400 {
		t.Fatalf("unexpected replay report %+v", report)
	}
	var har struct {
		Log struct {
			Entries []struct {
				Response struct{ Content struct{ Text string } }
			}
		}
	}
	readStagingJSON(t, filepath.Join(capture, "catalog.har"), &har)
	if want := fmt.Sprintf("%x", sha256.Sum256([]byte(har.Log.Entries[0].Response.Content.Text))); report.ResponseSHA256 != want {
		t.Fatalf("response digest %q, want %q", report.ResponseSHA256, want)
	}
	var replayed struct{ Outcome string }
	if err := json.Unmarshal(report.Observation, &replayed); err != nil || replayed.Outcome != report.LiveOutcome {
		t.Fatalf("replayed outcome %q differs from live %q (%v)", replayed.Outcome, report.LiveOutcome, err)
	}
	if len(live.Observation) == 0 {
		if report.AgreementBasis != "outcome" {
			t.Fatalf("expected outcome-only agreement, got %q", report.AgreementBasis)
		}
	} else {
		var want, got any
		if err := json.Unmarshal(live.Observation, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(report.Observation, &got); err != nil || !reflect.DeepEqual(got, want) ||
			report.AgreementBasis != "full-observation" {
			t.Fatalf("replayed observation %s differs from live %s (%v), basis %q", report.Observation, live.Observation, err, report.AgreementBasis)
		}
	}
	t.Logf("verified bundle %s replayed %s after snapshot expiry %s", bundleSHA, report.ReplayStartedAt, expiry)
}

func readStagingJSON(t *testing.T, path string, dst any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatal(err)
	}
}

func TestStagingPackageRejectsTamperedCapture(t *testing.T) {
	for name, control := range map[string]struct {
		change func(map[string]any, map[string]any)
		want   string
	}{
		"authorization header": {
			func(_ map[string]any, entry map[string]any) {
				entry["request"].(map[string]any)["headers"] = []map[string]string{
					{"name": "Authorization", "value": "synthetic-sensitive-marker"},
				}
			},
			"invalid sanitized single-exchange HAR",
		},
		"unapproved body field": {
			func(_ map[string]any, entry map[string]any) {
				resp := entry["response"].(map[string]any)
				content := resp["content"].(map[string]any)
				body := strings.TrimSpace(content["text"].(string))
				body = strings.TrimSuffix(body, "}") + `,"trace":"synthetic-sensitive-marker"}`
				content["text"], content["size"], resp["bodySize"] = body, len(body), len(body)
			},
			"differs from the reviewed synthetic page",
		},
		"changed snapshot timestamp": {
			func(metadata map[string]any, _ map[string]any) {
				metadata["snapshot"].(map[string]any)["validUntil"] = "2126-12-01T10:51:00Z"
			},
			"snapshot times differ",
		},
		"reversed validation times": {
			func(metadata map[string]any, _ map[string]any) {
				times := metadata["validationTimes"].([]any)
				times[0], times[1] = times[1], times[0]
			},
			"invalid staging clock evidence",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var har, metadata map[string]any
			readStagingJSON(t, filepath.Join(stagingCapture, "catalog.har"), &har)
			readStagingJSON(t, filepath.Join(stagingCapture, "traversal.json"), &metadata)
			entry := har["log"].(map[string]any)["entries"].([]any)[0].(map[string]any)
			control.change(metadata, entry)
			dir := t.TempDir()
			harWire := writeStagingJSON(t, filepath.Join(dir, "catalog.har"), har)
			// A self-consistent digest must not let unsanitized fields through.
			metadata["harSHA256"] = fmt.Sprintf("%x", sha256.Sum256(harWire))
			writeStagingJSON(t, filepath.Join(dir, "traversal.json"), metadata)
			out := filepath.Join(dir, "bundle.json")
			err := run([]string{"package-staging", "--capture", dir, "--out", out})
			if err == nil || !strings.Contains(err.Error(), control.want) || strings.Contains(err.Error(), "synthetic-sensitive-marker") {
				t.Fatalf("wanted sanitized %q rejection, got %v", control.want, err)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("invalid capture produced a bundle: %v", err)
			}
		})
	}
}

func TestStagingReplayRejectsDifferentReader(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "bundle.json")
	if err := run([]string{"package-staging", "--capture", stagingCapture, "--out", bundle}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	runner := filepath.Join(dir, "different-executable")
	if err := os.WriteFile(runner, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "report.json")
	err = run([]string{"replay-staging", "--bundle", bundle, "--sha256", fmt.Sprintf("%x", sha256.Sum256(data)),
		"--runner", runner, "--out", out})
	if err == nil || !strings.Contains(err.Error(), "replay runner digest mismatch") {
		t.Fatalf("wanted runner digest rejection, got %v", err)
	}
	var report struct{ Status, Stage, LiveOutcome string }
	readStagingJSON(t, out, &report)
	if report.Status != "incomplete" || report.Stage != "runner identity" || report.LiveOutcome != "passed" {
		t.Fatalf("unexpected report %+v", report)
	}
}

func TestStagingPackageAcceptsLegacyOutcomeEvidence(t *testing.T) {
	var metadata map[string]any
	readStagingJSON(t, filepath.Join(stagingCapture, "traversal.json"), &metadata)
	delete(metadata, "observation")
	dir := t.TempDir()
	writeStagingJSON(t, filepath.Join(dir, "traversal.json"), metadata)
	har, err := os.ReadFile(filepath.Join(stagingCapture, "catalog.har"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "catalog.har"), har, 0600); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "bundle.json")
	if err := run([]string{"package-staging", "--capture", dir, "--out", bundle}); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Traversal struct{ Outcome, ObservationSHA256 string }
	}
	readStagingJSON(t, bundle, &got)
	if got.Traversal.Outcome != "passed" || got.Traversal.ObservationSHA256 != "" {
		t.Fatalf("unexpected legacy evidence %+v", got)
	}
}

func writeStagingJSON(t *testing.T, path string, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestStagingPackageDoesNotReplaceCapture(t *testing.T) {
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Join(mustAbs(t, stagingCapture)), alias); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"catalog.har", "traversal.json"} {
		err := run([]string{"package-staging", "--capture", stagingCapture, "--out", filepath.Join(alias, name)})
		if err == nil || !strings.Contains(err.Error(), "output path must differ") {
			t.Fatalf("wanted output alias rejection for %s, got %v", name, err)
		}
	}
}

func mustAbs(t *testing.T, path string) string {
	t.Helper()
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return absolute
}
