package benchmark

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

func runScorecardOffline(args []string, out io.Writer) error {
	const usage = "usage: rv benchmark scorecard-offline --freeze FILE --freeze-sha256 FILE --split FILE --archives FILE --costs FILE --independent-pairs FILE"
	flags := flag.NewFlagSet("scorecard-offline", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	freezePath := flags.String("freeze", "", "retained freeze artifact")
	digestPath := flags.String("freeze-sha256", "", "retained freeze SHA-256 file")
	splitPath := flags.String("split", "", "original sealed split")
	archivePath := flags.String("archives", "", "array of held-out paired-control archives")
	costPath := flags.String("costs", "", "array of held-out paid-cost reports")
	pairPath := flags.String("independent-pairs", "", "array of independent-pair review references")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *freezePath == "" || *digestPath == "" || *splitPath == "" ||
		*archivePath == "" || *costPath == "" || *pairPath == "" {
		return errors.New(usage)
	}

	digest, err := readRetainedFreezeDigest(*digestPath)
	if err != nil {
		return err
	}
	input := scorecardInput{FreezeSHA256: digest}
	for _, artifact := range []struct {
		name, path string
		target     any
	}{
		{"freeze", *freezePath, &input.Freeze},
		{"split", *splitPath, &input.Split},
		{"held-out archives", *archivePath, &input.Archives},
		{"paid costs", *costPath, &input.Costs},
		{"independent pairs", *pairPath, &input.IndependentPairs},
	} {
		if err := readBenchmarkFile(artifact.path, artifact.target); err != nil {
			return fmt.Errorf("invalid %s: %w", artifact.name, err)
		}
	}
	if !input.Split.HoldoutSealed {
		return errors.New("expected the original sealed holdout split")
	}
	return writeScorecard(input, out)
}

func readRetainedFreezeDigest(path string) (string, error) {
	digest, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read retained freeze digest: %w", err)
	}
	pin := strings.TrimSpace(string(digest))
	if !sha256Text(pin) {
		return "", errors.New("retained freeze digest must be a lowercase SHA-256")
	}
	return pin, nil
}
