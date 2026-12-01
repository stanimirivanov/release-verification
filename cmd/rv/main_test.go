package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPaginationReplacesStaleEvidenceOnStartupFailure(t *testing.T) {
	for _, tool := range []string{"git", "go"} {
		for _, command := range []string{"compare", "replay"} {
			t.Run(command+"/"+tool, func(t *testing.T) {
				dir, bin := t.TempDir(), t.TempDir()
				t.Setenv("PATH", bin)
				t.Setenv("RV_ASSESSMENT_REVISION", "current-assessment")
				git := "#!/bin/sh\necho current-revision\n"
				if tool == "git" {
					git = "#!/bin/sh\nexit 97\n"
				}
				for path, content := range map[string]string{
					filepath.Join(bin, "git"):                     git,
					filepath.Join(bin, "go"):                      "#!/bin/sh\nexit 97\n",
					filepath.Join(dir, "consumer-reduction.json"): `{"status":"verified"}`,
					filepath.Join(dir, "shared-regression.json"):  `{"status":"verified"}`,
					filepath.Join(dir, "pagination-case.json"):    "case",
					filepath.Join(dir, "summary.md"):              "summary",
					filepath.Join(dir, "bundle.tar.gz"):           "archive",
				} {
					if err := os.WriteFile(path, []byte(content), 0700); err != nil {
						t.Fatal(err)
					}
				}
				args := []string{command, "--out", dir}
				name := "consumer-reduction.json"
				if command == "replay" {
					args = append(args, "--bundle", filepath.Join(dir, "bundle.tar.gz"), "--sha256", "fixture-sha")
					name = "shared-regression.json"
				}
				if err := run(args); err == nil {
					t.Fatal("startup failure succeeded")
				}
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				var report map[string]any
				if err := json.Unmarshal(data, &report); err != nil {
					t.Fatal(err)
				}
				if report["status"] != "incomplete" || report["stage"] != "runner startup" {
					t.Fatalf("unexpected startup evidence: %s", data)
				}
				if command == "compare" {
					for _, stale := range []string{"pagination-case.json", "summary.md", "shared-regression.json"} {
						if _, err := os.Stat(filepath.Join(dir, stale)); !os.IsNotExist(err) {
							t.Fatalf("expected %s to be removed: %v", stale, err)
						}
					}
					return
				}
				if report["assessmentRevision"] != "current-assessment" || report["replayAgreement"] != "unavailable" {
					t.Fatalf("unexpected replay context: %s", data)
				}
				for input, want := range map[string]string{"pagination-case.json": "case", "bundle.tar.gz": "archive"} {
					data, err := os.ReadFile(filepath.Join(dir, input))
					if err != nil || string(data) != want {
						t.Fatalf("replay changed %s: %q, %v", input, data, err)
					}
				}
			})
		}
	}
}

func TestPaginationHoldsEvidenceLockDuringPilot(t *testing.T) {
	flock, err := exec.LookPath("flock")
	if err != nil {
		t.Skip("lock probe requires flock")
	}
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("RV_TEST_FLOCK", flock)
	t.Setenv("RV_TEST_LOCK", filepath.Join(dir, ".rv", "write.lock"))
	for name, script := range map[string]string{
		"git": "#!/bin/sh\necho current-revision\n",
		"go": `#!/bin/sh
"$RV_TEST_FLOCK" -n -E 42 "$RV_TEST_LOCK" true
test "$?" -eq 42
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"compare", "--out", dir},
		{"replay", "--out", dir, "--bundle", filepath.Join(dir, "bundle.tar.gz"), "--sha256", "fixture-sha"},
	} {
		if err := run(args); err != nil {
			t.Errorf("%s pilot did not observe the evidence lock: %v", args[0], err)
		}
	}
}
