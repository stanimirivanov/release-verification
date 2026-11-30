// Command rv provides registration and pagination CI entry points.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/stanimirivanov/release-verification/internal/assessment"
	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
	"github.com/stanimirivanov/release-verification/internal/replay"
)

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: rv assess|live|registration|compare|replay|replay-case [flags]")
	}
	if args[0] == "replay-case" {
		return replay.Run(args[1:])
	}
	if args[0] == "assess" {
		return assessment.Run(args[1:], os.Stdin, os.Stdout)
	}
	if args[0] == "live" {
		return live.Run(args[1:], os.Stdin, os.Stdout)
	}
	if args[0] == "registration" {
		return registration.Run(args[1:], os.Stdin, os.Stdout)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	out := flags.String("out", "catalog-evidence", "evidence directory")
	test := "TestReduceCatalog"
	var bundle, sha *string
	switch args[0] {
	case "compare":
	case "replay":
		test = "TestPublishedPagination"
		bundle = flags.String("bundle", "", "published reduced archive (pagination-case.json must be alongside it)")
		sha = flags.String("sha256", "", "expected SHA-256 from producer")
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	dir, err := filepath.Abs(*out)
	if err != nil {
		return err
	}
	rev, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "test", "-count=1", "./pilot", "-run", "^"+test+"$")
	cmd.Env = append(os.Environ(), "RV_EVIDENCE_DIR="+dir, "RV_REVISION="+strings.TrimSpace(string(rev)))
	if bundle != nil {
		if *bundle == "" || *sha == "" {
			return fmt.Errorf("replay requires --bundle and --sha256")
		}
		path, err := filepath.Abs(*bundle)
		if err != nil {
			return err
		}
		cmd.Env = append(cmd.Env, "RV_BUNDLE="+path, "RV_SHA256="+*sha)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
