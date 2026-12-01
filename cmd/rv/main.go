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
	"github.com/stanimirivanov/release-verification/internal/benchmark"
	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
	"github.com/stanimirivanov/release-verification/internal/replay"
)

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: rv assess|live|registration|benchmark|compare|replay|replay-case|package-staging|replay-staging|reduce-staging|review-staging|replay-approved-staging [flags]")
	}
	if args[0] == "replay-approved-staging" {
		return replay.RunApprovedStaging(args[1:])
	}
	if args[0] == "review-staging" {
		return replay.ReviewStaging(args[1:])
	}
	if args[0] == "reduce-staging" {
		return replay.ReduceStaging(args[1:])
	}
	if args[0] == "replay-staging" {
		return replay.RunStaging(args[1:])
	}
	if args[0] == "package-staging" {
		return replay.PackageStaging(args[1:])
	}
	if args[0] == "replay-case" {
		return replay.Run(args[1:])
	}
	if args[0] == "benchmark" {
		return benchmark.Run(args[1:], os.Stdin, os.Stdout)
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
	env := os.Environ()
	if bundle != nil {
		if *bundle == "" || *sha == "" {
			return fmt.Errorf("replay requires --bundle and --sha256")
		}
		path, err := filepath.Abs(*bundle)
		if err != nil {
			return err
		}
		env = append(env, "RV_BUNDLE="+path, "RV_SHA256="+*sha)
	}
	lock, err := filestate.Lock(filepath.Join(dir, ".rv"))
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := beginPaginationAttempt(dir, args[0]); err != nil {
		return err
	}
	rev, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "test", "-count=1", "./pilot", "-run", "^"+test+"$")
	cmd.Env = append(env, "RV_EVIDENCE_DIR="+dir, "RV_REVISION="+strings.TrimSpace(string(rev)))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Publish the current attempt before resolving the revision or loading the pilot.
// The pilot replaces this report with fuller evidence once it starts running.
func beginPaginationAttempt(dir, command string) error {
	report := map[string]any{"status": "incomplete", "stage": "runner startup"}
	if command == "replay" {
		report["replayAgreement"] = "unavailable"
		report["providerConformance"] = "not evaluated"
		report["replay"] = map[string]any{"bundleSHA256": "", "captureProvenance": "", "cells": nil}
		for k, env := range map[string]string{
			"assessmentRevision": "RV_ASSESSMENT_REVISION",
			"liveFinding":        "RV_LIVE_FINDING",
		} {
			if value := os.Getenv(env); value != "" {
				report[k] = value
			}
		}
		return filestate.Write(filepath.Join(dir, "shared-regression.json"), report)
	}

	report["contractSHA256"] = ""
	report["reducedBundleSHA256"] = ""
	report["live"] = nil
	report["trials"] = nil
	report["replays"] = nil
	if err := filestate.Write(filepath.Join(dir, "consumer-reduction.json"), report); err != nil {
		return err
	}
	for _, name := range []string{"pagination-case.json", "summary.md", "shared-regression.json"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
