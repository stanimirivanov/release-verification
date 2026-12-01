package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func stagingReviewInputs(t *testing.T) (string, string, string, string) {
	t.Helper()
	dir := os.Getenv("RV_STAGING_REDUCTION")
	if dir == "" {
		t.Skip("requires a verified staging reduction evidence directory")
	}
	bundle := filepath.Join(dir, "accepted-bundle.json")
	return bundle, stagingReductionFileSHA(t, bundle), filepath.Join(dir, "reduction.json"),
		filepath.Join(dir, "accepted-replay.json")
}

func TestReviewStagingShowsSanitizedComparison(t *testing.T) {
	bundle, sha, reduction, replay := stagingReviewInputs(t)
	out := filepath.Join(t.TempDir(), "review.json")
	if err := run([]string{"review-staging", "--bundle", bundle, "--sha256", sha, "--reduction", reduction,
		"--replay", replay, "--out", out}); err != nil {
		t.Fatal(err)
	}
	var review struct {
		Proposed struct {
			BundleSHA256 string
			Cases        map[string]struct {
				ObservedPages, ClaimedPages int
				OfflineOutcome              string
				CatalogReturned             bool
				UnknownCursorHTTPStatus     int
				Pages                       []struct{ RequestCursor, NextCursor string }
			}
			Reduction struct {
				InputExchanges, RetainedExchanges        int
				DuplicateBaseline, BaselineResourceTrial struct{ Outcome string }
			}
		}
		Diff                struct{ Kind string }
		RedactionCategories []string
	}
	readStagingJSON(t, out, &review)
	candidate, baseline := review.Proposed.Cases["candidate"], review.Proposed.Cases["baseline"]
	if review.Diff.Kind != "baseline-to-candidate" || review.Proposed.BundleSHA256 != sha ||
		len(review.RedactionCategories) == 0 || len(review.Proposed.Cases) != 4 ||
		candidate.ObservedPages != 2 || candidate.ClaimedPages != 3 || candidate.OfflineOutcome != "failed" ||
		candidate.CatalogReturned || candidate.UnknownCursorHTTPStatus != 400 ||
		baseline.OfflineOutcome != "passed" || len(baseline.Pages) != 3 ||
		baseline.Pages[0].NextCursor != "page-1" || baseline.Pages[1].NextCursor != "page-2" ||
		len(candidate.Pages) != 2 || candidate.Pages[1].RequestCursor != "page-1" || candidate.Pages[1].NextCursor != "" ||
		review.Proposed.Cases["baseline-control"].OfflineOutcome != "passed" ||
		review.Proposed.Cases["candidate-control"].OfflineOutcome != "passed" {
		t.Fatalf("unexpected review comparison: %+v", review)
	}
	trials := review.Proposed.Reduction
	if trials.InputExchanges != 10 || trials.RetainedExchanges != 7 ||
		trials.DuplicateBaseline.Outcome != "removed" || trials.BaselineResourceTrial.Outcome != "rejected" {
		t.Fatalf("unexpected review reduction: %+v", trials)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []string{"sanitizedHAR", "provider.example", "auth.example", "pilot-env-0"} {
		if strings.Contains(string(data), excluded) {
			t.Fatalf("review contains unapproved data: %s", excluded)
		}
	}
}

func TestReplayApprovedStagingBindsBothOwnersToExactBundle(t *testing.T) {
	bundle, sha, reduction, replay := stagingReviewInputs(t)
	dir := t.TempDir()
	review := filepath.Join(dir, "review.json")
	if err := run([]string{"review-staging", "--bundle", bundle, "--sha256", sha, "--reduction", reduction,
		"--replay", replay, "--out", review}); err != nil {
		t.Fatal(err)
	}
	signers, perfeng, argus := stagingReviewTestApprovals(t, review)
	out := filepath.Join(dir, "report.json")
	runner := filepath.Join(dir, "intentionally-missing-runner")
	replayArgs := func(path, digest, perfengSig, argusSig string) []string {
		return []string{"replay-approved-staging", "--bundle", path, "--sha256", digest, "--review", review,
			"--perfeng-signature", perfengSig, "--argus-signature", argusSig, "--signers", signers,
			"--runner", runner, "--out", out}
	}
	stagingCase := struct {
		Status, Stage, BundleSHA256 string
		Approval                    *struct {
			ReviewSHA256   string
			Perfeng, Argus struct {
				Principal, KeyFingerprint string
			}
		}
	}{}
	if err := run(replayArgs(bundle, sha, perfeng, argus)); err == nil || !strings.Contains(err.Error(), "not an executable regular file") {
		t.Fatalf("want runner failure only after both approvals verify, got %v", err)
	}
	readStagingJSON(t, out, &stagingCase)
	if stagingCase.Status != "incomplete" || stagingCase.Stage != "runner identity" || stagingCase.BundleSHA256 != sha ||
		stagingCase.Approval == nil || stagingCase.Approval.ReviewSHA256 != stagingReductionFileSHA(t, review) ||
		stagingCase.Approval.Perfeng.Principal != "perfeng" || stagingCase.Approval.Argus.Principal != "argus-assertion-owner" ||
		stagingCase.Approval.Perfeng.KeyFingerprint == stagingCase.Approval.Argus.KeyFingerprint {
		t.Fatalf("unexpected approval evidence: %+v", stagingCase)
	}

	for _, test := range []struct {
		name, bundle, sha, perfeng, argus, failure, stage string
	}{
		{"missing Argus approval", bundle, sha, perfeng, filepath.Join(dir, "missing.sig"), "Argus approval", "owner approvals"},
		{"swapped approvals", bundle, sha, argus, perfeng, "Perfeng confirmation", "owner approvals"},
		{"wrong bytes", changedStagingReviewBytes(t, bundle), sha, perfeng, argus, "bundle digest mismatch", "bundle identity"},
		{"different digest", "", "", perfeng, argus, "review does not match the proposed bundle", "review identity"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.bundle == "" {
				test.bundle = changedStagingReviewBytes(t, bundle)
				test.sha = stagingReductionFileSHA(t, test.bundle)
			}
			if err := run(replayArgs(test.bundle, test.sha, test.perfeng, test.argus)); err == nil || !strings.Contains(err.Error(), test.failure) {
				t.Fatalf("want %q, got %v", test.failure, err)
			}
			stagingCase.Approval = nil
			readStagingJSON(t, out, &stagingCase)
			if stagingCase.Status != "incomplete" || stagingCase.Stage != test.stage || stagingCase.Approval != nil {
				t.Fatalf("approval failure was published incorrectly: %+v", stagingCase)
			}
		})
	}
}

func stagingReviewTestApprovals(t *testing.T, review string) (string, string, string) {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("requires OpenSSH ssh-keygen for test-only owner keys")
	}
	dir := t.TempDir()
	trust := filepath.Join(dir, "allowed-signers")
	var keys strings.Builder
	var signatures []string
	for _, principal := range []string{"perfeng", "argus-assertion-owner"} {
		key := filepath.Join(dir, principal)
		stagingReviewTestSSH(t, "-q", "-t", "ed25519", "-N", "", "-f", key)
		pub, err := os.ReadFile(key + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		keys.WriteString(principal + " " + string(pub))
		input := key + ".json"
		data, err := os.ReadFile(review)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(input, data, 0600); err != nil {
			t.Fatal(err)
		}
		stagingReviewTestSSH(t, "-Y", "sign", "-f", key, "-n", "release-verification-staging-review", input)
		signatures = append(signatures, input+".sig")
	}
	if err := os.WriteFile(trust, []byte(keys.String()), 0600); err != nil {
		t.Fatal(err)
	}
	return trust, signatures[0], signatures[1]
}

func stagingReviewTestSSH(t *testing.T, args ...string) {
	t.Helper()
	if output, err := exec.Command("ssh-keygen", args...).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, output)
	}
}

func changedStagingReviewBytes(t *testing.T, original string) string {
	t.Helper()
	data, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), filepath.Base(original))
	if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReviewStagingDiffsAcceptedAndProposedRevisions(t *testing.T) {
	acceptedBundle, acceptedSHA, acceptedReduction, acceptedReplay := stagingReviewInputs(t)
	proposedDir := os.Getenv("RV_STAGING_PROPOSED_REDUCTION")
	if proposedDir == "" {
		t.Skip("requires a second independently verified staging reduction")
	}
	dir := t.TempDir()
	acceptedReview := filepath.Join(dir, "accepted-review.json")
	reviewArgs := func(bundle, sha, reduction, replay, out string) []string {
		return []string{"review-staging", "--bundle", bundle, "--sha256", sha, "--reduction", reduction,
			"--replay", replay, "--out", out}
	}
	if err := run(reviewArgs(acceptedBundle, acceptedSHA, acceptedReduction, acceptedReplay, acceptedReview)); err != nil {
		t.Fatal(err)
	}
	signers, perfeng, argus := stagingReviewTestApprovals(t, acceptedReview)

	bundle := filepath.Join(proposedDir, "accepted-bundle.json")
	sha := stagingReductionFileSHA(t, bundle)
	if sha == acceptedSHA {
		t.Fatal("revision test requires a changed bundle digest")
	}
	out := filepath.Join(dir, "proposed-review.json")
	args := append(reviewArgs(bundle, sha, filepath.Join(proposedDir, "reduction.json"),
		filepath.Join(proposedDir, "accepted-replay.json"), out),
		"--accepted-bundle", acceptedBundle, "--accepted-review", acceptedReview, "--accepted-perfeng-signature", perfeng,
		"--accepted-argus-signature", argus, "--signers", signers)

	if err := run(args); err != nil {
		t.Fatal(err)
	}
	var review struct {
		Diff struct {
			Kind, BeforeBundleSHA256, AfterBundleSHA256, BeforeReviewSHA256 string
			Cases                                                           []struct {
				From, To      string
				Before, After struct{ HARSHA256 string }
				ChangedFields []string
			}
		}
	}
	readStagingJSON(t, out, &review)
	diff := review.Diff
	if diff.Kind != "accepted-to-proposed" || diff.BeforeBundleSHA256 != acceptedSHA ||
		diff.AfterBundleSHA256 != sha || diff.BeforeReviewSHA256 != stagingReductionFileSHA(t, acceptedReview) ||
		len(diff.Cases) != 4 {
		t.Fatalf("unexpected revision diff: %+v", diff)
	}
	for _, changed := range diff.Cases {
		if changed.From != changed.To || changed.Before.HARSHA256 == changed.After.HARSHA256 ||
			!slices.Contains(changed.ChangedFields, "harSHA256") {
			t.Fatalf("revision diff fails to show capture change: %+v", changed)
		}
	}

	// A byte change in the accepted review cannot be used to establish the comparison basis.
	args[len(args)-7] = changedStagingReviewBytes(t, acceptedReview)
	if err := run(args); err == nil || !strings.Contains(err.Error(), "signature did not verify") {
		t.Fatalf("wanted rejection of modified accepted review, got %v", err)
	}
}

func TestReviewStagingRejectsMismatchedEvidence(t *testing.T) {
	bundle, sha, reduction, replay := stagingReviewInputs(t)
	const marker = "synthetic-sensitive-marker"
	for _, test := range []struct {
		name, input, diagnostic string
		mutate                  func(map[string]any)
	}{
		{"unmatched request accepted", replay, "offline replay evidence does not match the capture", func(report map[string]any) {
			cases := report["cases"].(map[string]any)
			candidate := cases["candidate"].(map[string]any)
			candidate["unmatchedStatuses"].(map[string]any)["unknownCursor"] = 200
		}},
		{"incorrect response digest", replay, "offline replay evidence does not match the capture", func(report map[string]any) {
			cases := report["cases"].(map[string]any)
			baseline := cases["baseline"].(map[string]any)
			baseline["requests"].([]any)[0].(map[string]any)["responseSHA256"] = strings.Repeat("a", 64)
		}},
		{"unapproved observation field", replay, "offline replay evidence does not match the capture", func(report map[string]any) {
			cases := report["cases"].(map[string]any)
			baseline := cases["baseline"].(map[string]any)
			baseline["observation"].(map[string]any)["output"].(map[string]any)["unexpected"] = marker
		}},
		{"unapproved trial evidence", reduction, "staging reduction evidence does not verify", func(report map[string]any) {
			report["baselineResourceTrial"].(map[string]any)["removedResourceID"] = marker
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			var evidence map[string]any
			readStagingJSON(t, test.input, &evidence)
			test.mutate(evidence)
			bad := filepath.Join(dir, filepath.Base(test.input))
			writeStagingJSON(t, bad, evidence)
			reductionPath, replayPath := reduction, replay
			if test.input == reduction {
				reductionPath = bad
			} else {
				replayPath = bad
			}
			out := filepath.Join(dir, "review.json")
			err := run([]string{"review-staging", "--bundle", bundle, "--sha256", sha,
				"--reduction", reductionPath, "--replay", replayPath, "--out", out})
			if err == nil || !strings.Contains(err.Error(), test.diagnostic) || strings.Contains(err.Error(), marker) {
				t.Fatalf("want safe %q error, got %v", test.diagnostic, err)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("a review must not be published with substitute evidence: %v", err)
			}
		})
	}
}

func TestReplayApprovedStagingChecksDigestBeforeOwnerInputs(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(bundle, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "report.json")
	sha := strings.Repeat("a", 64)
	missing := filepath.Join(dir, "missing")
	err := run([]string{"replay-approved-staging", "--bundle", bundle, "--sha256", sha,
		"--review", missing, "--perfeng-signature", missing, "--argus-signature", missing,
		"--signers", missing, "--runner", missing, "--out", out})
	if err == nil || !strings.Contains(err.Error(), "bundle digest mismatch") {
		t.Fatalf("want digest gate before any required owner or runner input, got %v", err)
	}
	var report struct{ Status, Stage, BundleSHA256 string }
	readStagingJSON(t, out, &report)
	if report.Status != "incomplete" || report.Stage != "bundle identity" || report.BundleSHA256 != sha {
		t.Fatalf("unexpected report: %+v", report)
	}
}
