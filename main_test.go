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
	configs, ordered, err := loadModuleDeps("gomlx.yaml")
	if err != nil {
		t.Fatalf("loadModuleDeps(\"gomlx.yaml\") failed: %v", err)
	}
	if len(configs) != 12 || len(ordered) != 12 {
		t.Fatalf("got %d configs and %d ordered modules, want 12", len(configs), len(ordered))
	}
	if ordered[0] != "compute" {
		t.Errorf("first ordered module = %q, want \"compute\"", ordered[0])
	}
	if ordered[len(ordered)-1] != "gomlx/examples" {
		t.Errorf("last ordered module = %q, want \"gomlx/examples\"", ordered[len(ordered)-1])
	}

	for _, mod := range []string{
		"go-huggingface/modeltests/internal/generators/yzma",
		"onnx-gomlx/modeltests/internal/generators/ort",
	} {
		cfg, ok := configs[mod]
		if !ok {
			t.Fatalf("expected module %q in gomlx.yaml", mod)
		}
		if !cfg.NoTag {
			t.Errorf("module %q: NoTag = false, want true", mod)
		}
		if len(cfg.Deps) != 1 || cfg.Deps[0] != "go-huggingface" {
			t.Errorf("module %q: Deps = %v, want [go-huggingface]", mod, cfg.Deps)
		}
	}
	if configs["gomlx"].NoTag {
		t.Errorf("module \"gomlx\": NoTag = true, want false")
	}

	// Verify undefined dependency error
	if _, err := computeTopologicalOrder(map[string]ModuleConfig{
		"a": {Deps: []string{"missing"}},
	}); err == nil {
		t.Errorf("expected error for undefined dependency, got nil")
	}

	// Verify cycle detection
	if _, err := computeTopologicalOrder(map[string]ModuleConfig{
		"a": {Deps: []string{"b"}},
		"b": {Deps: []string{"a"}},
	}); err == nil {
		t.Errorf("expected error for dependency cycle, got nil")
	}

	// Verify no_tag module cannot be depended on (must be a leaf module)
	if _, err := computeTopologicalOrder(map[string]ModuleConfig{
		"leaf": {NoTag: true},
		"app":  {Deps: []string{"leaf"}},
	}); err == nil {
		t.Errorf("expected error when depending on a no_tag module, got nil")
	} else if !strings.Contains(err.Error(), "no_tag") {
		t.Errorf("unexpected error message for no_tag dependency: %v", err)
	}
}

func TestLoadModuleDepsYAMLOptions(t *testing.T) {
	tmpDir := t.TempDir()

	// Valid mixed shorthand, null, and object forms.
	validPath := filepath.Join(tmpDir, "valid.yaml")
	validYAML := `
root:
lib:
  - root
tool_no_deps:
  no_tag: true
tool_with_deps:
  deps:
    - lib
  no_tag: true
`
	if err := os.WriteFile(validPath, []byte(validYAML), 0o644); err != nil {
		t.Fatalf("WriteFile valid.yaml: %v", err)
	}
	configs, ordered, err := loadModuleDeps(validPath)
	if err != nil {
		t.Fatalf("loadModuleDeps(valid.yaml) failed: %v", err)
	}
	if len(ordered) != 4 {
		t.Fatalf("len(ordered) = %d, want 4", len(ordered))
	}
	if configs["root"].NoTag || len(configs["root"].Deps) != 0 {
		t.Errorf("root config = %+v, want empty Deps and NoTag=false", configs["root"])
	}
	if !configs["tool_no_deps"].NoTag || len(configs["tool_no_deps"].Deps) != 0 {
		t.Errorf("tool_no_deps config = %+v, want empty Deps and NoTag=true", configs["tool_no_deps"])
	}
	if !configs["tool_with_deps"].NoTag || len(configs["tool_with_deps"].Deps) != 1 || configs["tool_with_deps"].Deps[0] != "lib" {
		t.Errorf("tool_with_deps config = %+v, want Deps=[lib] and NoTag=true", configs["tool_with_deps"])
	}

	// Unknown option key should fail fast.
	unknownPath := filepath.Join(tmpDir, "unknown.yaml")
	unknownYAML := `
root: []
tool:
  deps: [root]
  notag: true
`
	if err := os.WriteFile(unknownPath, []byte(unknownYAML), 0o644); err != nil {
		t.Fatalf("WriteFile unknown.yaml: %v", err)
	}
	if _, _, err := loadModuleDeps(unknownPath); err == nil {
		t.Errorf("expected error for unknown module option 'notag', got nil")
	}

	// Non-leaf no_tag module in YAML should fail.
	nonLeafPath := filepath.Join(tmpDir, "nonleaf.yaml")
	nonLeafYAML := `
internal_tool:
  no_tag: true
consumer:
  - internal_tool
`
	if err := os.WriteFile(nonLeafPath, []byte(nonLeafYAML), 0o644); err != nil {
		t.Fatalf("WriteFile nonleaf.yaml: %v", err)
	}
	if _, _, err := loadModuleDeps(nonLeafPath); err == nil {
		t.Errorf("expected error for non-leaf no_tag module, got nil")
	}
}

func TestUpdateAllModulesTagDryRun(t *testing.T) {
	var err error
	moduleConfigs, moduleDirs, err = loadModuleDeps("gomlx.yaml")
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
	moduleConfigs, moduleDirs, err = loadModuleDeps("gomlx.yaml")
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

// addTestSubmodule adds a submodule go.mod inside an existing git repository and commits it.
func addTestSubmodule(t *testing.T, repoDir, subRelPath, modName string, deps map[string]string) {
	t.Helper()
	subDir := filepath.Join(repoDir, subRelPath)
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", subDir, err)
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
	if err := os.WriteFile(filepath.Join(subDir, "go.mod"), []byte(goMod.String()), 0o644); err != nil {
		t.Fatalf("WriteFile submodule go.mod: %v", err)
	}
	for _, args := range [][]string{
		{"add", filepath.Join(subRelPath, "go.mod")},
		{"commit", "-m", "add/update submodule " + subRelPath},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
}

func TestUpdateAllModulesNoTagDryRun(t *testing.T) {
	configs := map[string]ModuleConfig{
		"lib":                  {Deps: nil},
		"lib/internal/tool":    {Deps: []string{"lib"}, NoTag: true},
		"other":                {Deps: nil},
		"other/internal/gen":   {Deps: []string{"lib"}, NoTag: true},
	}
	ordered, err := computeTopologicalOrder(configs)
	if err != nil {
		t.Fatalf("computeTopologicalOrder: %v", err)
	}
	moduleConfigs = configs
	moduleDirs = ordered

	origDryRun := *flagDryRun
	origForce := *flagForce
	*flagDryRun = true
	defer func() {
		*flagDryRun = origDryRun
		*flagForce = origForce
	}()

	t.Run("submodule commit does not bump parent repo", func(t *testing.T) {
		*flagForce = false
		tmpDir := t.TempDir()

		// lib is tagged v0.1.0; then a commit is made ONLY inside lib/internal/tool.
		libDir := filepath.Join(tmpDir, "lib")
		initTestGitRepo(t, libDir, "example.com/lib", nil, "v0.1.0", false)
		addTestSubmodule(t, libDir, "internal/tool", "example.com/lib/internal/tool", map[string]string{
			"example.com/lib": "v0.1.0",
		})

		otherDir := filepath.Join(tmpDir, "other")
		initTestGitRepo(t, otherDir, "example.com/other", nil, "v0.2.0", false)
		addTestSubmodule(t, otherDir, "internal/gen", "example.com/other/internal/gen", map[string]string{
			"example.com/lib": "v0.1.0",
		})

		if err := updateAllModules(tmpDir, "patch"); err != nil {
			t.Fatalf("updateAllModules failed: %v", err)
		}

		wantResults := []ModuleResult{
			{ModuleName: "example.com/lib", TagOrHash: "v0.1.0", Updated: false},
			{ModuleName: "example.com/other", TagOrHash: "v0.2.0", Updated: false},
			{ModuleName: "example.com/lib/internal/tool", TagOrHash: "(no tag)", Updated: false},
			{ModuleName: "example.com/other/internal/gen", TagOrHash: "(no tag)", Updated: false},
		}
		if len(moduleResults) != len(wantResults) {
			t.Fatalf("len(moduleResults) = %d, want %d: %+v", len(moduleResults), len(wantResults), moduleResults)
		}
		for i, want := range wantResults {
			if moduleResults[i] != want {
				t.Errorf("moduleResults[%d] = %+v, want %+v", i, moduleResults[i], want)
			}
		}
	})

	t.Run("no_tag submodule updates deps without tagging or bumping parent repo", func(t *testing.T) {
		*flagForce = false
		tmpDir := t.TempDir()

		// lib has a root commit after v0.1.0 -> bumps to v0.1.1.
		libDir := filepath.Join(tmpDir, "lib")
		initTestGitRepo(t, libDir, "example.com/lib", nil, "v0.1.0", true)
		addTestSubmodule(t, libDir, "internal/tool", "example.com/lib/internal/tool", map[string]string{
			"example.com/lib": "v0.1.0",
		})

		// other has no root commits -> stays v0.2.0, even though other/internal/gen updates its dep on lib.
		otherDir := filepath.Join(tmpDir, "other")
		initTestGitRepo(t, otherDir, "example.com/other", nil, "v0.2.0", false)
		addTestSubmodule(t, otherDir, "internal/gen", "example.com/other/internal/gen", map[string]string{
			"example.com/lib": "v0.1.0",
		})

		if err := updateAllModules(tmpDir, "patch"); err != nil {
			t.Fatalf("updateAllModules failed: %v", err)
		}

		wantResults := []ModuleResult{
			{ModuleName: "example.com/lib", TagOrHash: "v0.1.1", Updated: true},
			{ModuleName: "example.com/other", TagOrHash: "v0.2.0", Updated: false},
			{ModuleName: "example.com/lib/internal/tool", TagOrHash: "(no tag)", Updated: true},
			{ModuleName: "example.com/other/internal/gen", TagOrHash: "(no tag)", Updated: true},
		}
		if len(moduleResults) != len(wantResults) {
			t.Fatalf("len(moduleResults) = %d, want %d: %+v", len(moduleResults), len(wantResults), moduleResults)
		}
		for i, want := range wantResults {
			if moduleResults[i] != want {
				t.Errorf("moduleResults[%d] = %+v, want %+v", i, moduleResults[i], want)
			}
		}
		if repoBumped["other"] {
			t.Errorf("repoBumped[\"other\"] = true, want false")
		}
		if got := repoVersions["other"].Semver(); got != "v0.2.0" {
			t.Errorf("repoVersions[\"other\"] = %q, want \"v0.2.0\"", got)
		}
		if _, ok := moduleTags["example.com/lib/internal/tool"]; ok {
			t.Errorf("no_tag module should not be recorded in moduleTags")
		}
	})

	t.Run("force still skips tagging no_tag modules", func(t *testing.T) {
		*flagForce = true
		tmpDir := t.TempDir()

		libDir := filepath.Join(tmpDir, "lib")
		initTestGitRepo(t, libDir, "example.com/lib", nil, "v0.1.0", false)
		addTestSubmodule(t, libDir, "internal/tool", "example.com/lib/internal/tool", map[string]string{
			"example.com/lib": "v0.1.0",
		})

		otherDir := filepath.Join(tmpDir, "other")
		initTestGitRepo(t, otherDir, "example.com/other", nil, "v0.2.0", false)
		addTestSubmodule(t, otherDir, "internal/gen", "example.com/other/internal/gen", map[string]string{
			"example.com/lib": "v0.2.0", // already matches bumped version
		})

		if err := updateAllModules(tmpDir, "minor"); err != nil {
			t.Fatalf("updateAllModules with -force failed: %v", err)
		}

		wantResults := []ModuleResult{
			{ModuleName: "example.com/lib", TagOrHash: "v0.2.0", Updated: true},
			{ModuleName: "example.com/other", TagOrHash: "v0.3.0", Updated: true},
			{ModuleName: "example.com/lib/internal/tool", TagOrHash: "(no tag)", Updated: true},
			{ModuleName: "example.com/other/internal/gen", TagOrHash: "(no tag)", Updated: false},
		}
		if len(moduleResults) != len(wantResults) {
			t.Fatalf("len(moduleResults) = %d, want %d: %+v", len(moduleResults), len(wantResults), moduleResults)
		}
		for i, want := range wantResults {
			if moduleResults[i] != want {
				t.Errorf("moduleResults[%d] = %+v, want %+v", i, moduleResults[i], want)
			}
		}
	})
}

