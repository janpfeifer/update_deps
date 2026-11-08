// Copyright 2023-2026 The GoMLX Authors. SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionBump(t *testing.T) {
	v := Version{Major: 1, Minor: 4, Patch: 9, RC: "rc1"}

	patchVer, err := v.Bump("patch")
	if err != nil {
		t.Fatalf("Bump(\"patch\") returned unexpected error: %v", err)
	}
	if patchVer != (Version{Major: 1, Minor: 4, Patch: 10}) {
		t.Errorf("Bump(\"patch\") = %+v, want {Major:1 Minor:4 Patch:10}", patchVer)
	}

	minorVer, err := v.Bump("minor")
	if err != nil {
		t.Fatalf("Bump(\"minor\") returned unexpected error: %v", err)
	}
	if minorVer != (Version{Major: 1, Minor: 5, Patch: 0}) {
		t.Errorf("Bump(\"minor\") = %+v, want {Major:1 Minor:5 Patch:0}", minorVer)
	}

	majorVer, err := v.Bump("major")
	if err != nil {
		t.Fatalf("Bump(\"major\") returned unexpected error: %v", err)
	}
	if majorVer != (Version{Major: 2, Minor: 0, Patch: 0}) {
		t.Errorf("Bump(\"major\") = %+v, want {Major:2 Minor:0 Patch:0}", majorVer)
	}

	if _, err := v.Bump("invalid"); err == nil {
		t.Errorf("Bump(\"invalid\") expected error, got nil")
	}
}

func TestValidateTagFlag(t *testing.T) {
	validCases := map[string]string{
		"":        "",
		"patch":   "patch",
		"minor":   "minor",
		"major":   "major",
		" MINOR ": "minor",
		"Major":   "major",
	}
	for input, want := range validCases {
		got, err := validateTagFlag(input)
		if err != nil {
			t.Errorf("validateTagFlag(%q) unexpected error: %v", input, err)
		}
		if got != want {
			t.Errorf("validateTagFlag(%q) = %q, want %q", input, got, want)
		}
	}

	invalidCases := []string{"true", "false", "rc", "v1.0.0", "micro"}
	for _, input := range invalidCases {
		if _, err := validateTagFlag(input); err == nil {
			t.Errorf("validateTagFlag(%q) expected error, got nil", input)
		}
	}
}

func TestRenderSummaryTable(t *testing.T) {
	results := []ModuleResult{
		{ModuleName: "github.com/gomlx/compute", TagOrHash: "v0.1.25", Updated: false},
		{ModuleName: "github.com/gomlx/gomlx", TagOrHash: "v0.29.0", Updated: true},
	}

	out := renderSummaryTable(results)
	t.Logf("Rendered table:\n%s", out)

	for _, expected := range []string{
		"Module",
		"Tag / Commit",
		"Updated",
		"github.com/gomlx/compute",
		"v0.1.25",
		"☐",
		"github.com/gomlx/gomlx",
		"v0.29.0",
		"☑",
	} {
		if !strings.Contains(out, expected) {
			t.Errorf("renderSummaryTable output missing %q:\n%s", expected, out)
		}
	}
}

func initTestGitRepo(t *testing.T, dir string, modName string, deps map[string]string, tag string, extraCommitAfterTag bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", dir, err)
	}

	var goMod strings.Builder
	goMod.WriteString("module " + modName + "\n\ngo 1.26\n")
	if len(deps) > 0 {
		goMod.WriteString("\nrequire (\n")
		for dep, ver := range deps {
			goMod.WriteString("\t" + dep + " " + ver + "\n")
		}
		goMod.WriteString(")\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod.String()), 0o644); err != nil {
		t.Fatalf("WriteFile go.mod: %v", err)
	}

	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	runGit("add", "go.mod")
	runGit("commit", "-m", "initial commit")
	if tag != "" {
		runGit("tag", tag)
	}
	if extraCommitAfterTag {
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("updated\n"), 0o644); err != nil {
			t.Fatalf("WriteFile README.md: %v", err)
		}
		runGit("add", "README.md")
		runGit("commit", "-m", "new feature")
	}
}

func TestLoadModuleDeps(t *testing.T) {
	deps, ordered, err := loadModuleDeps("gomlx.yaml")
	if err != nil {
		t.Fatalf("loadModuleDeps(\"gomlx.yaml\") failed: %v", err)
	}
	if len(deps) != 10 || len(ordered) != 10 {
		t.Fatalf("got %d deps and %d ordered modules, want 10", len(deps), len(ordered))
	}
	if ordered[0] != "compute" {
		t.Errorf("first ordered module = %q, want \"compute\"", ordered[0])
	}
	if ordered[len(ordered)-1] != "gomlx/examples" {
		t.Errorf("last ordered module = %q, want \"gomlx/examples\"", ordered[len(ordered)-1])
	}

	// Verify undefined dependency error
	if _, err := computeTopologicalOrder(map[string][]string{
		"a": {"missing"},
	}); err == nil {
		t.Errorf("expected error for undefined dependency, got nil")
	}

	// Verify cycle detection
	if _, err := computeTopologicalOrder(map[string][]string{
		"a": {"b"},
		"b": {"a"},
	}); err == nil {
		t.Errorf("expected error for dependency cycle, got nil")
	}
}

func TestUpdateAllModulesTagDryRun(t *testing.T) {
	var err error
	moduleDeps, moduleDirs, err = loadModuleDeps("gomlx.yaml")
	if err != nil {
		t.Fatalf("loadModuleDeps(\"gomlx.yaml\"): %v", err)
	}

	origDryRun := *flagDryRun
	*flagDryRun = true
	defer func() { *flagDryRun = origDryRun }()

	for _, tc := range []struct {
		bumpType       string
		wantGoXlaTag   string
		wantGomlxTag   string
	}{
		{bumpType: "patch", wantGoXlaTag: "v0.4.26", wantGomlxTag: "v0.28.10"},
		{bumpType: "minor", wantGoXlaTag: "v0.5.0", wantGomlxTag: "v0.29.0"},
		{bumpType: "major", wantGoXlaTag: "v1.0.0", wantGomlxTag: "v1.0.0"},
	} {
		t.Run(tc.bumpType, func(t *testing.T) {
			tmpDir := t.TempDir()

			// compute: at v0.1.25 with no commits since tag -> should NOT be bumped
			initTestGitRepo(t, filepath.Join(tmpDir, "compute"), "github.com/gomlx/compute", nil, "v0.1.25", false)

			// go-xla: at v0.4.25 with a commit since tag -> SHOULD be bumped
			initTestGitRepo(t, filepath.Join(tmpDir, "go-xla"), "github.com/gomlx/go-xla", map[string]string{
				"github.com/gomlx/compute": "v0.1.25",
			}, "v0.4.25", true)

			// gomlx: at v0.28.9 with no commits since tag, but depends on go-xla (which bumped) -> SHOULD be bumped
			initTestGitRepo(t, filepath.Join(tmpDir, "gomlx"), "github.com/gomlx/gomlx", map[string]string{
				"github.com/gomlx/compute": "v0.1.25",
				"github.com/gomlx/go-xla":  "v0.4.25",
			}, "v0.28.9", false)

			if err := updateAllModules(tmpDir, tc.bumpType); err != nil {
				t.Fatalf("updateAllModules(%q) failed: %v", tc.bumpType, err)
			}

			if len(moduleResults) != 3 {
				t.Fatalf("len(moduleResults) = %d, want 3", len(moduleResults))
			}

			wantResults := []ModuleResult{
				{ModuleName: "github.com/gomlx/compute", TagOrHash: "v0.1.25", Updated: false},
				{ModuleName: "github.com/gomlx/go-xla", TagOrHash: tc.wantGoXlaTag, Updated: true},
				{ModuleName: "github.com/gomlx/gomlx", TagOrHash: tc.wantGomlxTag, Updated: true},
			}
			for i, want := range wantResults {
				if moduleResults[i] != want {
					t.Errorf("moduleResults[%d] = %+v, want %+v", i, moduleResults[i], want)
				}
			}
		})
	}
}

func TestUpdateAllModulesTagForceDryRun(t *testing.T) {
	var err error
	moduleDeps, moduleDirs, err = loadModuleDeps("gomlx.yaml")
	if err != nil {
		t.Fatalf("loadModuleDeps(\"gomlx.yaml\"): %v", err)
	}

	origDryRun := *flagDryRun
	origForce := *flagForce
	*flagDryRun = true
	*flagForce = true
	defer func() {
		*flagDryRun = origDryRun
		*flagForce = origForce
	}()

	tmpDir := t.TempDir()

	// All repos have NO new commits since their latest tag, yet -force should bump all of them.
	initTestGitRepo(t, filepath.Join(tmpDir, "compute"), "github.com/gomlx/compute", nil, "v0.1.25", false)
	initTestGitRepo(t, filepath.Join(tmpDir, "go-xla"), "github.com/gomlx/go-xla", map[string]string{
		"github.com/gomlx/compute": "v0.1.25",
	}, "v0.4.25", false)
	initTestGitRepo(t, filepath.Join(tmpDir, "gomlx"), "github.com/gomlx/gomlx", map[string]string{
		"github.com/gomlx/compute": "v0.1.25",
		"github.com/gomlx/go-xla":  "v0.4.25",
	}, "v0.28.9", false)

	if err := updateAllModules(tmpDir, "minor"); err != nil {
		t.Fatalf("updateAllModules(\"minor\") with -force failed: %v", err)
	}

	wantResults := []ModuleResult{
		{ModuleName: "github.com/gomlx/compute", TagOrHash: "v0.2.0", Updated: true},
		{ModuleName: "github.com/gomlx/go-xla", TagOrHash: "v0.5.0", Updated: true},
		{ModuleName: "github.com/gomlx/gomlx", TagOrHash: "v0.29.0", Updated: true},
	}
	if len(moduleResults) != len(wantResults) {
		t.Fatalf("len(moduleResults) = %d, want %d", len(moduleResults), len(wantResults))
	}
	for i, want := range wantResults {
		if moduleResults[i] != want {
			t.Errorf("moduleResults[%d] = %+v, want %+v", i, moduleResults[i], want)
		}
	}
}

