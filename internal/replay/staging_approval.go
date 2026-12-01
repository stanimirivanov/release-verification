package replay

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/microcksfixture"
	"golang.org/x/crypto/ssh"
)

const (
	stagingReviewNamespace  = "release-verification-staging-review"
	stagingPerfengPrincipal = "perfeng"
	stagingArgusPrincipal   = "argus-assertion-owner"
)

type stagingApprovalEvidence struct {
	ReviewSHA256 string                     `json:"reviewSHA256"`
	Perfeng      stagingApprovalAttribution `json:"perfeng"`
	Argus        stagingApprovalAttribution `json:"argus"`
}

type stagingApprovalAttribution struct {
	Principal       string `json:"principal"`
	KeyFingerprint  string `json:"keyFingerprint"`
	SignatureSHA256 string `json:"signatureSHA256"`
}

type stagingApprovalFiles struct {
	review, perfeng, argus, signers string
}

func RunApprovedStaging(args []string) (result error) {
	f := flag.NewFlagSet("replay-approved-staging", flag.ContinueOnError)
	bundle := f.String("bundle", "", "approved staging comparison bundle")
	sha := f.String("sha256", "", "exact approved bundle SHA-256")
	review := f.String("review", "", "signed staging review document")
	perfeng := f.String("perfeng-signature", "", "Perfeng scope and build confirmation")
	argus := f.String("argus-signature", "", "Argus assertion owner approval")
	signers := f.String("signers", "", "independently trusted OpenSSH allowed-signers file")
	runner := f.String("runner", "", "locally authorized Argus executable pinned in the review")
	out := f.String("out", "", "replay report path")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *bundle == "" || !digest.MatchString(*sha) || *review == "" ||
		*perfeng == "" || *argus == "" || *signers == "" || *runner == "" || *out == "" {
		return errors.New("replay-approved-staging requires --bundle, --sha256, --review, --perfeng-signature, --argus-signature, --signers, --runner and --out")
	}
	if err := distinctOutput(*out, *bundle, *review, *perfeng, *argus, *signers, *runner); err != nil {
		return err
	}
	report := stagingComparisonReport{Status: "incomplete", Stage: "bundle identity", BundleSHA: *sha}
	if err := filestate.Write(*out, report); err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, filestate.Write(*out, report))
	}()

	prepared, err := loadStagingReviewBundle(*bundle, *sha)
	if err != nil {
		return err
	}
	files := stagingApprovalFiles{*review, *perfeng, *argus, *signers}
	report.Stage = "review identity"
	document, data, err := loadStagingReviewDocument(files.review)
	if err != nil {
		return err
	}

	if err := validateStagingApprovalReview(document, *sha, prepared); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report.Stage = "owner approvals"
	approval, err := verifyStagingOwnerApprovals(ctx, data, files)
	if err != nil {
		return err
	}
	report.Approval = &approval
	return runPreparedStagingComparison(ctx, *runner, *out, time.Now().UTC(), prepared, &report, microcksfixture.RunIsolated)
}

func loadStagingReviewDocument(path string) (stagingReview, []byte, error) {
	var review stagingReview
	data, err := readInput(path, 1<<20)
	if err != nil || decodeStaging(data, &review) != nil || review.SchemaVersion != stagingReviewSchema {
		return review, nil, errors.New("invalid staging approval review")
	}
	return review, data, nil
}

func validateStagingApprovalReview(review stagingReview, sha string, prepared []preparedStagingCase) error {
	proposed := review.Proposed
	if proposed.BundleSHA256 != sha || proposed.MicrocksImage != microcksfixture.Image ||
		review.Scope != reviewScope || !slices.Equal(review.RedactionCategories, reviewRedactions) ||
		len(proposed.Cases) != len(prepared) || !digest.MatchString(proposed.ReductionSHA256) || !digest.MatchString(proposed.ReplaySHA256) {
		return errors.New("review does not match the proposed bundle or approved staging scope")
	}
	for _, c := range prepared {
		expected, err := summarizeStagingReviewCase(c)
		if err != nil {
			return err
		}
		summary := proposed.Cases[c.spec.name]
		if summary.UnknownCursor < 400 || summary.UnknownCursor > 499 {
			return errors.New("review lacks the unexpected-cursor rejection")
		}
		expected.stagingReviewOffline = reviewOffline(c.spec, summary.UnknownCursor)
		if !reflect.DeepEqual(summary, expected) || c.Traversal.ObservationSHA != reviewObservationSHA(c.spec) {
			return fmt.Errorf("%s: review does not match the proposed bundle", c.spec.name)
		}
	}
	reduction, err := expectedStagingReduction(prepared, sha)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(proposed.Reduction, reduction) {
		return errors.New("review reduction does not match the proposed bundle")
	}
	return validateStagingApprovalDiff(review)
}

func validateStagingApprovalDiff(review stagingReview) error {
	diff := review.Diff
	proposed := review.Proposed
	invalid := errors.New("review does not contain a valid staging revision diff")
	switch diff.Kind {
	case "baseline-to-candidate":
		if !reflect.DeepEqual(diff, initialStagingReviewDiff(proposed)) {
			return invalid
		}
	case "accepted-to-proposed":
		if diff.AfterBundleSHA256 != proposed.BundleSHA256 || !digest.MatchString(diff.BeforeBundleSHA256) ||
			!digest.MatchString(diff.BeforeReviewSHA256) {
			return invalid
		}
		if diff.BeforeBundleSHA256 != diff.AfterBundleSHA256 && (diff.BeforeReduction == nil ||
			diff.BeforeReduction.AcceptedSHA256 != diff.BeforeBundleSHA256) {
			return invalid
		}
		seen := make(map[string]bool)
		for _, change := range diff.Cases {
			after, ok := proposed.Cases[change.To]
			if !ok || change.From != change.To || seen[change.To] || reflect.DeepEqual(change.Before, after) ||
				!reflect.DeepEqual(change, compareStagingReviewCases(change.From, change.To, change.Before, after)) {
				return invalid
			}
			seen[change.To] = true
		}
	default:
		return invalid
	}
	return nil
}

func verifyStagingOwnerApprovals(ctx context.Context, review []byte, files stagingApprovalFiles) (stagingApprovalEvidence, error) {
	var evidence stagingApprovalEvidence
	trust, err := readInput(files.signers, 16<<10)
	if err != nil {
		return evidence, errors.New("cannot read trusted staging signers")
	}
	keys, err := stagingOwnerKeys(trust)
	if err != nil {
		return evidence, err
	}
	scratch, err := os.MkdirTemp("", "rv-staging-approval-*")
	if err != nil {
		return evidence, err
	}
	defer os.RemoveAll(scratch)
	signers := filepath.Join(scratch, "allowed-signers")
	if err := os.WriteFile(signers, trust, 0600); err != nil {
		return evidence, err
	}

	evidence.ReviewSHA256 = SHA256(review)
	for _, owner := range []struct {
		principal, role, signature string
		attribution                *stagingApprovalAttribution
	}{
		{stagingPerfengPrincipal, "Perfeng confirmation", files.perfeng, &evidence.Perfeng},
		{stagingArgusPrincipal, "Argus approval", files.argus, &evidence.Argus},
	} {
		signature, err := readInput(owner.signature, 16<<10)
		if err != nil {
			return evidence, fmt.Errorf("%s signature is unreadable", owner.role)
		}
		path := filepath.Join(scratch, owner.principal+".sig")
		if err := os.WriteFile(path, signature, 0600); err != nil {
			return evidence, err
		}
		if err := verifyStagingSignature(ctx, review, signers, owner.principal, path); err != nil {
			return evidence, fmt.Errorf("%s: %w", owner.role, err)
		}
		*owner.attribution = stagingApprovalAttribution{
			Principal: owner.principal, KeyFingerprint: keys[owner.principal], SignatureSHA256: SHA256(signature),
		}
	}
	return evidence, nil
}

func stagingOwnerKeys(trust []byte) (map[string]string, error) {
	keys := make(map[string]string, 2)
	invalid := errors.New("trusted signers must contain distinct Ed25519 keys for perfeng and argus-assertion-owner")
	for line := range strings.SplitSeq(string(trust), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		separator := strings.IndexAny(line, " \t")
		if separator < 0 {
			return nil, invalid
		}
		principal, public := line[:separator], line[separator+1:]
		if (principal != stagingPerfengPrincipal && principal != stagingArgusPrincipal) || keys[principal] != "" {
			return nil, invalid
		}
		key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(public))
		if err != nil || len(options) != 0 || len(rest) != 0 || key.Type() != ssh.KeyAlgoED25519 {
			return nil, invalid
		}
		keys[principal] = ssh.FingerprintSHA256(key)
	}
	perfeng, argus := keys[stagingPerfengPrincipal], keys[stagingArgusPrincipal]
	if perfeng == "" || argus == "" || perfeng == argus {
		return nil, invalid
	}
	return keys, nil
}

func verifyStagingSignature(ctx context.Context, review []byte, signers, principal, signature string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh-keygen", "-Y", "verify", "-f", signers,
		"-I", principal, "-n", stagingReviewNamespace, "-s", signature)
	cmd.Stdin = bytes.NewReader(review)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return errors.New("signature did not verify for the exact review document")
	}
	return nil
}
