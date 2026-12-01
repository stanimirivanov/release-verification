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

func TestStagingComparisonRejectsUnsanitizedClockEvidence(t *testing.T) {
	capture, runner := os.Getenv("RV_STAGING_COMPARISON"), os.Getenv("RV_STAGING_READER")
	if capture == "" || runner == "" {
		t.Skip("requires a stopped four-traversal staging capture and its pinned Argus runner")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.json")
	if err := run([]string{"package-staging", "--comparison", "--capture", capture, "--out", path}); err != nil {
		t.Fatal(err)
	}
	var bundle struct {
		SchemaVersion int                       `json:"schemaVersion"`
		MicrocksImage string                    `json:"microcksImage"`
		Cases         map[string]map[string]any `json:"cases"`
	}
	readStagingJSON(t, path, &bundle)
	const marker = "synthetic-sensitive-marker"
	bundle.Cases["candidate"]["traversal"].(map[string]any)["validationTimes"] = []string{marker}
	wire := writeStagingJSON(t, path, bundle)
	out := filepath.Join(dir, "report.json")
	err := run([]string{"replay-staging", "--bundle", path, "--sha256", fmt.Sprintf("%x", sha256.Sum256(wire)),
		"--runner", "/bin/true", "--out", out})
	if err == nil || !strings.Contains(err.Error(), "invalid staging clock evidence") {
		t.Fatalf("wanted rejection before runner identity checks, got %v", err)
	}
	report, err := os.ReadFile(out)
	if err != nil || strings.Contains(string(report), marker) {
		t.Fatalf("report must exclude unsanitized traversal metadata (%v)", err)
	}
}

func TestStagingComparisonReplaysAllFourTraversals(t *testing.T) {
	capture, runner := os.Getenv("RV_STAGING_COMPARISON"), os.Getenv("RV_STAGING_READER")
	if capture == "" || runner == "" {
		t.Skip("requires a stopped four-traversal staging capture and its pinned Argus runner")
	}
	protocol := os.Getenv("RV_STAGING_PROTOCOL")
	if protocol == "" {
		protocol = "http"
	}
	dir := t.TempDir()
	bundle := filepath.Join(dir, "bundle.json")
	if err := run([]string{"package-staging", "--comparison", "--capture", capture, "--out", bundle}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	out := filepath.Join(dir, "report.json")
	if err := run([]string{"replay-staging", "--bundle", bundle, "--sha256", digest, "--runner", runner, "--out", out}); err != nil {
		t.Fatal(err)
	}

	type traversedRequest struct{ Method, Path, RawQuery, ResponseSHA256 string }
	var report struct {
		Status, LiveFinding, BundleSHA256 string
		Cases                             map[string]struct {
			Status, ReplayAgreement, ReplayProtocol     string
			HARSHA256, ProviderBuildSHA256, TraversalID string
			ReaderRevision, AssertionRevision           string
			ValidationTimes, RecordedValidationTimes    []string
			Observation                                 json.RawMessage
			Requests                                    []traversedRequest
			RequestOrderBasis, AgreementBasis           string
			ReplayStartedAt                             time.Time
			UnmatchedStatuses                           map[string]int
		}
	}
	readStagingJSON(t, out, &report)
	if report.Status != "verified" || report.LiveFinding != "newly exposed failure" || report.BundleSHA256 != digest || len(report.Cases) != 4 {
		t.Fatalf("unexpected comparison report %+v", report)
	}
	for name, queries := range map[string][]string{
		"baseline":          {"", "cursor=page-1", "cursor=page-2"},
		"candidate":         {"", "cursor=page-1"},
		"baseline-control":  {""},
		"candidate-control": {""},
	} {
		got := report.Cases[name]
		var live struct {
			HARSHA256, ProviderBuildSHA256, TraversalID string
			ReaderRevision, AssertionRevision           string
			ValidationTimes                             []string
			Observation                                 json.RawMessage
			Snapshot                                    struct{ ValidUntil string }
		}
		readStagingJSON(t, filepath.Join(capture, name, "traversal.json"), &live)
		expiry, err := time.Parse(time.RFC3339Nano, live.Snapshot.ValidUntil)
		if err != nil {
			t.Fatal(err)
		}
		orderBasis := "http"
		if protocol == "verified-microcks-body" {
			orderBasis = "closed-transport"
		}
		if got.RequestOrderBasis != orderBasis || got.AgreementBasis != "full-observation" || !got.ReplayStartedAt.After(expiry) ||
			got.Status != "verified" || got.ReplayAgreement != "agreed" || got.ReplayProtocol != protocol ||
			got.HARSHA256 != live.HARSHA256 || got.TraversalID != live.TraversalID || got.ProviderBuildSHA256 != live.ProviderBuildSHA256 ||
			got.ReaderRevision != live.ReaderRevision || got.AssertionRevision != live.AssertionRevision ||
			!reflect.DeepEqual(got.ValidationTimes, live.ValidationTimes) ||
			!reflect.DeepEqual(got.RecordedValidationTimes, live.ValidationTimes) ||
			got.UnmatchedStatuses["unknownCursor"] != 400 {
			t.Fatalf("%s had unexpected replay evidence %+v", name, got)
		}

		var replayed, original any
		if err := json.Unmarshal(got.Observation, &replayed); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(live.Observation, &original); err != nil || !reflect.DeepEqual(replayed, original) {
			t.Fatalf("%s replayed %s, live %s (%v)", name, got.Observation, live.Observation, err)
		}
		var har struct {
			Log struct {
				Entries []struct {
					Response struct{ Content struct{ Text string } }
				}
			}
		}
		readStagingJSON(t, filepath.Join(capture, name, "catalog.har"), &har)
		if len(got.Requests) != len(queries) || len(har.Log.Entries) != len(queries) {
			t.Fatalf("%s made unexpected replay requests %+v", name, got.Requests)
		}
		for i, query := range queries {
			want := traversedRequest{
				Method: "GET", Path: "/v1/performance-catalog", RawQuery: query,
				ResponseSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(har.Log.Entries[i].Response.Content.Text))),
			}
			if got.Requests[i] != want {
				t.Fatalf("%s request %d = %+v, want %+v", name, i, got.Requests[i], want)
			}
		}
	}
	t.Logf("verified full comparison bundle %s (%s)", digest, protocol)
}
