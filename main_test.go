// Copyright 2023-2026 The GoMLX Authors. SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
	if len(configs) != 15 || len(ordered) != 15 {
		t.Fatalf("got %d configs and %d ordered modules, want 15", len(configs), len(ordered))
	}
	if ordered[0] != "compute" {
		t.Errorf("first ordered module = %q, want \"compute\"", ordered[0])
	}
	if !configs["ollame"].NoMajor {
		t.Errorf("module \"ollame\": NoMajor = false, want true")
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

	// Verify -tag=major -force bumps normal modules to v1.0.0 while no_major modules (ollame) bump minor (v0.1.5 -> v0.2.0).
	tmpDirMajor := t.TempDir()
	initTestGitRepo(t, filepath.Join(tmpDirMajor, "compute"), "github.com/gomlx/compute", nil, "v0.1.49", false)
	initTestGitRepo(t, filepath.Join(tmpDirMajor, "gomlx"), "github.com/gomlx/gomlx", map[string]string{
		"github.com/gomlx/compute": "v0.1.49",
	}, "v0.28.57", false)
	initTestGitRepo(t, filepath.Join(tmpDirMajor, "ollame"), "github.com/gomlx/ollame", map[string]string{
		"github.com/gomlx/compute": "v0.1.49",
		"github.com/gomlx/gomlx":   "v0.28.57",
	}, "v0.1.5", false)

	if err := updateAllModules(tmpDirMajor, "major"); err != nil {
		t.Fatalf("updateAllModules(\"major\") with -force failed: %v", err)
	}
	wantMajorResults := []ModuleResult{
		{ModuleName: "github.com/gomlx/compute", TagOrHash: "v1.0.0", Updated: true},
		{ModuleName: "github.com/gomlx/gomlx", TagOrHash: "v1.0.0", Updated: true},
		{ModuleName: "github.com/gomlx/ollame", TagOrHash: "v0.2.0", Updated: true},
	}
	if !slices.Equal(moduleResults, wantMajorResults) {
		t.Errorf("major force results = %+v, want %+v", moduleResults, wantMajorResults)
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

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestPrependChangelogHeader(t *testing.T) {
	origNow := nowFunc
	origDryRun := *flagDryRun
	nowFunc = func() time.Time { return time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC) }
	defer func() {
		nowFunc = origNow
		*flagDryRun = origDryRun
	}()

	t.Run("missing changelog is a no-op", func(t *testing.T) {
		*flagDryRun = false
		tmpDir := t.TempDir()
		updated, err := prependChangelogHeader(tmpDir, Version{Major: 0, Minor: 1, Patch: 2})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if updated {
			t.Errorf("updated = true, want false when docs/CHANGELOG.md does not exist")
		}
	})

	t.Run("dry-run reports update without modifying file", func(t *testing.T) {
		*flagDryRun = true
		tmpDir := t.TempDir()
		docsDir := filepath.Join(tmpDir, "docs")
		if err := os.MkdirAll(docsDir, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		origContent := "- 2026-11-26:\n  - Feature A\n"
		clPath := filepath.Join(docsDir, "CHANGELOG.md")
		if err := os.WriteFile(clPath, []byte(origContent), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		updated, err := prependChangelogHeader(tmpDir, Version{Major: 0, Minor: 2, Patch: 0})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !updated {
			t.Errorf("updated = false, want true in dry-run")
		}
		got, err := os.ReadFile(clPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if string(got) != origContent {
			t.Errorf("dry-run modified CHANGELOG.md: got %q, want %q", string(got), origContent)
		}
	})

	t.Run("hasChangelogVersionHeader boundary checks", func(t *testing.T) {
		if !hasChangelogVersionHeader("# v0.4.2, 2026-11-28\n\n- entry\n", "v0.4.2") {
			t.Errorf("expected match for # version with comma")
		}
		if !hasChangelogVersionHeader("## v1.0.0 - 2027-01-01\n\n- entry\n", "v1.0.0") {
			t.Errorf("expected match for ## version with dash")
		}
		if !hasChangelogVersionHeader("# v0.4.2\n", "v0.4.2") {
			t.Errorf("expected match for exact version alone")
		}
		if hasChangelogVersionHeader("## v0.4.26 - 2026-11-28\n\n- entry\n", "v0.4.2") {
			t.Errorf("v0.4.2 must not match v0.4.26")
		}
	})

	t.Run("end-to-end tag bump prepends changelog before tagging and stays clean on re-run", func(t *testing.T) {
		*flagDryRun = false
		tmpDir := t.TempDir()

		// Create a local bare remote and a repo with docs/CHANGELOG.md and a submodule.
		bareDir := filepath.Join(tmpDir, "lib.git")
		if err := os.MkdirAll(bareDir, 0o755); err != nil {
			t.Fatalf("MkdirAll bare: %v", err)
		}
		runGitTest(t, bareDir, "init", "--bare", "-b", "main")

		libDir := filepath.Join(tmpDir, "lib")
		initTestGitRepo(t, libDir, "example.com/lib", nil, "", false)
		if err := os.MkdirAll(filepath.Join(libDir, "docs"), 0o755); err != nil {
			t.Fatalf("MkdirAll docs: %v", err)
		}
		initialCL := "- 2026-11-26:\n  - Initial release notes.\n"
		clPath := filepath.Join(libDir, "docs", "CHANGELOG.md")
		if err := os.WriteFile(clPath, []byte(initialCL), 0o644); err != nil {
			t.Fatalf("WriteFile CHANGELOG.md: %v", err)
		}
		// Add a minimal main.go so `go mod tidy` succeeds cleanly without network.
		if err := os.WriteFile(filepath.Join(libDir, "lib.go"), []byte("package lib\n"), 0o644); err != nil {
			t.Fatalf("WriteFile lib.go: %v", err)
		}
		runGitTest(t, libDir, "add", "docs/CHANGELOG.md", "lib.go")
		runGitTest(t, libDir, "commit", "-m", "add changelog and lib.go")
		runGitTest(t, libDir, "tag", "v0.1.0")

		// Add a new commit after v0.1.0 to trigger a bump.
		if err := os.WriteFile(filepath.Join(libDir, "README.md"), []byte("new feature\n"), 0o644); err != nil {
			t.Fatalf("WriteFile README.md: %v", err)
		}
		runGitTest(t, libDir, "add", "README.md")
		runGitTest(t, libDir, "commit", "-m", "add feature")
		runGitTest(t, libDir, "remote", "add", "origin", bareDir)
		runGitTest(t, libDir, "push", "-u", "origin", "main", "--tags")

		// Add a submodule without its own docs/CHANGELOG.md.
		addTestSubmodule(t, libDir, "sub", "example.com/lib/sub", nil)
		if err := os.WriteFile(filepath.Join(libDir, "sub", "sub.go"), []byte("package sub\n"), 0o644); err != nil {
			t.Fatalf("WriteFile sub.go: %v", err)
		}
		runGitTest(t, libDir, "add", "sub/sub.go")
		runGitTest(t, libDir, "commit", "-m", "add sub.go")
		runGitTest(t, libDir, "push", "origin", "main")

		configs := map[string]ModuleConfig{
			"lib":     {Deps: nil},
			"lib/sub": {Deps: []string{"lib"}},
		}
		ordered, err := computeTopologicalOrder(configs)
		if err != nil {
			t.Fatalf("computeTopologicalOrder: %v", err)
		}
		moduleConfigs = configs
		moduleDirs = ordered

		// First run: bumps lib to v0.1.1, prepends header once, commits, pushes, tags v0.1.1 and sub/v0.1.1.
		if err := updateAllModules(tmpDir, "patch"); err != nil {
			t.Fatalf("first updateAllModules failed: %v", err)
		}

		wantCL := "## v0.1.1 - 2026-11-28\n\n" + initialCL
		gotCL, err := os.ReadFile(clPath)
		if err != nil {
			t.Fatalf("ReadFile CHANGELOG.md: %v", err)
		}
		if string(gotCL) != wantCL {
			t.Errorf("CHANGELOG.md after bump:\ngot:\n%s\nwant:\n%s", string(gotCL), wantCL)
		}

		// Verify tag v0.1.1 points to HEAD (which includes the changelog commit).
		headHash := runGitTest(t, libDir, "rev-parse", "HEAD")
		tagHash := runGitTest(t, libDir, "rev-parse", "v0.1.1")
		if tagHash != headHash {
			t.Errorf("tag v0.1.1 points to %s, want HEAD %s", tagHash, headHash)
		}
		// Verify remote has both tags.
		remoteTags := runGitTest(t, bareDir, "tag", "-l")
		for _, wantTag := range []string{"v0.1.1", "sub/v0.1.1"} {
			if !strings.Contains(remoteTags, wantTag) {
				t.Errorf("remote tags missing %q:\n%s", wantTag, remoteTags)
			}
		}

		// Second run: nothing changed since v0.1.1 -> both modules kept, changelog unchanged.
		if err := updateAllModules(tmpDir, "patch"); err != nil {
			t.Fatalf("second updateAllModules failed: %v", err)
		}
		wantSecond := []ModuleResult{
			{ModuleName: "example.com/lib", TagOrHash: "v0.1.1", Updated: false},
			{ModuleName: "example.com/lib/sub", TagOrHash: "v0.1.1", Updated: false},
		}
		if len(moduleResults) != len(wantSecond) {
			t.Fatalf("second run len(moduleResults) = %d, want %d", len(moduleResults), len(wantSecond))
		}
		for i, want := range wantSecond {
			if moduleResults[i] != want {
				t.Errorf("second run moduleResults[%d] = %+v, want %+v", i, moduleResults[i], want)
			}
		}
		gotCLAfter, err := os.ReadFile(clPath)
		if err != nil {
			t.Fatalf("ReadFile CHANGELOG.md after second run: %v", err)
		}
		if string(gotCLAfter) != wantCL {
			t.Errorf("CHANGELOG.md changed on second run:\ngot:\n%s\nwant:\n%s", string(gotCLAfter), wantCL)
		}
	})
}

func TestCollectManagedModules(t *testing.T) {
	tmpDir := t.TempDir()

	writeGoMod := func(relDir, modName string) {
		t.Helper()
		dir := filepath.Join(tmpDir, relDir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+modName+"\n\ngo 1.26\n"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s/go.mod): %v", dir, err)
		}
	}

	writeGoMod("compute", "github.com/gomlx/compute")
	writeGoMod("gomlx", "github.com/gomlx/gomlx")
	writeGoMod("gomlx-extra", "github.com/gomlx/gomlx-extra")
	writeGoMod("gomlx/examples", "github.com/gomlx/gomlx/examples")
	writeGoMod("only-sub/sub", "github.com/gomlx/only-sub/sub")

	got := collectManagedModules(tmpDir, []string{
		"compute",
		"gomlx",
		"gomlx-extra",
		"gomlx/examples",
		"only-sub/sub",
		"does-not-exist",
	})
	want := []string{
		"github.com/gomlx/compute",
		"github.com/gomlx/gomlx",
		"github.com/gomlx/gomlx-extra",
		"github.com/gomlx/only-sub/sub",
	}
	if !slices.Equal(got, want) {
		t.Errorf("collectManagedModules = %v, want %v", got, want)
	}
}

func TestMergeGoPatternList(t *testing.T) {
	tests := []struct {
		name     string
		existing string
		patterns []string
		want     string
	}{
		{
			name:     "empty existing",
			existing: "",
			patterns: []string{"github.com/gomlx/compute", "github.com/gomlx/gomlx"},
			want:     "github.com/gomlx/compute,github.com/gomlx/gomlx",
		},
		{
			name:     "existing none is replaced",
			existing: "none",
			patterns: []string{"github.com/gomlx/gomlx"},
			want:     "github.com/gomlx/gomlx",
		},
		{
			name:     "preserves existing and deduplicates",
			existing: "corp.example.com, github.com/gomlx/compute ,corp.example.com",
			patterns: []string{"github.com/gomlx/compute", "github.com/gomlx/gomlx"},
			want:     "corp.example.com,github.com/gomlx/compute,github.com/gomlx/gomlx",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeGoPatternList(tc.existing, tc.patterns); got != tc.want {
				t.Errorf("mergeGoPatternList(%q, %v) = %q, want %q", tc.existing, tc.patterns, got, tc.want)
			}
		})
	}
}

func TestManagedGoEnv(t *testing.T) {
	origManaged := managedModules
	defer func() { managedModules = origManaged }()

	t.Run("empty returns nil", func(t *testing.T) {
		managedModules = nil
		if got := managedGoEnv(); got != nil {
			t.Errorf("managedGoEnv() = %v, want nil", got)
		}
	})

	t.Run("inherits GOPRIVATE and appends managed plus extra modules", func(t *testing.T) {
		t.Setenv("GOPRIVATE", "corp.example.com")
		t.Setenv("GONOPROXY", "")
		t.Setenv("GONOSUMDB", "")

		managedModules = []string{"github.com/gomlx/compute", "github.com/gomlx/gomlx"}
		got := managedGoEnv("github.com/gomlx/gomlx/examples", "github.com/gomlx/go-xla")
		want := []string{
			"GONOPROXY=corp.example.com,github.com/gomlx/compute,github.com/gomlx/go-xla,github.com/gomlx/gomlx",
			"GONOSUMDB=corp.example.com,github.com/gomlx/compute,github.com/gomlx/go-xla,github.com/gomlx/gomlx",
		}
		if !slices.Equal(got, want) {
			t.Errorf("managedGoEnv() = %v, want %v", got, want)
		}
	})

	t.Run("preserves separate GONOPROXY and GONOSUMDB overrides", func(t *testing.T) {
		t.Setenv("GOPRIVATE", "ignored.example.com")
		t.Setenv("GONOPROXY", "proxy-bypass.example.com")
		t.Setenv("GONOSUMDB", "sumdb-bypass.example.com")

		managedModules = []string{"github.com/gomlx/gomlx"}
		got := managedGoEnv()
		want := []string{
			"GONOPROXY=proxy-bypass.example.com,github.com/gomlx/gomlx",
			"GONOSUMDB=sumdb-bypass.example.com,github.com/gomlx/gomlx",
		}
		if !slices.Equal(got, want) {
			t.Errorf("managedGoEnv() = %v, want %v", got, want)
		}
	})
}

