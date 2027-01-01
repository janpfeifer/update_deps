// Copyright 2023-2026 The GoMLX Authors. SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"gopkg.in/yaml.v3"
)

var (
	flagDeps   = flag.String("deps", "", "Path to YAML file mapping module directories to their dependencies (required)")
	flagTag    = flag.String("tag", "", `Update dependencies based on tags and bump version ("major", "minor", or "patch") where needed`)
	flagForce  = flag.Bool("force", false, "Force version bump in -tag mode even if the module and its dependencies have not changed")
	flagDryRun = flag.Bool("dry-run", false, "Preview updates and version bumps without committing, tagging, or pushing")
)

// ModuleResult holds the summary outcome for a processed module.
type ModuleResult struct {
	ModuleName string
	TagOrHash  string
	Updated    bool
}

// ModuleConfig holds the dependency list and options for a single module in the YAML config.
// It supports both the shorthand list form (a list of dependency paths) and the mapping form:
//
//	my/module:
//	  deps:
//	    - other/module
//	  no_tag: true
type ModuleConfig struct {
	Deps    []string `yaml:"deps"`
	NoTag   bool     `yaml:"no_tag"`
	NoMajor bool     `yaml:"no_major"`
}

// UnmarshalYAML implements yaml.Unmarshaler so a module entry can be either
// a plain sequence of dependency paths or a mapping with "deps" and options.
func (c *ModuleConfig) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.AliasNode && value.Alias != nil {
		value = value.Alias
	}
	switch value.Kind {
	case yaml.SequenceNode:
		var deps []string
		if err := value.Decode(&deps); err != nil {
			return err
		}
		c.Deps = deps
		return nil
	case yaml.ScalarNode:
		if value.Tag == "!!null" {
			return nil
		}
		return fmt.Errorf("invalid module config: expected a dependency list or mapping, got %s", value.ShortTag())
	case yaml.MappingNode:
		for i := 0; i < len(value.Content); i += 2 {
			key := value.Content[i].Value
			val := value.Content[i+1]
			switch key {
			case "deps":
				if err := val.Decode(&c.Deps); err != nil {
					return fmt.Errorf("invalid deps field: %w", err)
				}
			case "no_tag":
				if err := val.Decode(&c.NoTag); err != nil {
					return fmt.Errorf("invalid no_tag field: %w", err)
				}
			case "no_major":
				if err := val.Decode(&c.NoMajor); err != nil {
					return fmt.Errorf("invalid no_major field: %w", err)
				}
			default:
				return fmt.Errorf("unknown module option %q (supported options: deps, no_tag, no_major)", key)
			}
		}
		return nil
	default:
		return fmt.Errorf("invalid module config: expected a dependency list or mapping, got %s", value.ShortTag())
	}
}

// moduleDirs defines the order in which repositories and sub-modules should be processed.
// Initialized in topological order based on moduleConfigs loaded from the -deps YAML file.
var moduleDirs []string

// moduleConfigs maps each module directory path to its dependencies and options.
var moduleConfigs map[string]ModuleConfig

// moduleHashes stores the mapping from module name to its latest commit hash (for hash mode).
var moduleHashes = make(map[string]string)

// moduleTags stores the mapping from module name to its latest Version (for tag mode).
var moduleTags = make(map[string]Version)

// repoVersions stores the canonical current Version for each git repository.
var repoVersions = make(map[string]Version)

// repoBumped tracks whether a repository's version has already been bumped in the current run.
var repoBumped = make(map[string]bool)

// moduleResults stores the processing summary for all modules in order.
var moduleResults []ModuleResult

// managedModules stores the sorted, deduplicated Go module path prefixes managed
// by the current run, used to populate GONOPROXY and GONOSUMDB for go get and go mod tidy.
var managedModules []string

// nowFunc returns the current time; overridden in tests for deterministic dates.
var nowFunc = time.Now

func init() {
	flag.BoolVar(flagDryRun, "dry", false, "Alias for -dry-run")
}

// loadModuleDeps reads a YAML file mapping module directories to their dependencies and options,
// validates the dependency graph, and computes their topological processing order.
func loadModuleDeps(path string) (map[string]ModuleConfig, []string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read deps file %s: %w", path, err)
	}
	var configs map[string]ModuleConfig
	if err := yaml.Unmarshal(data, &configs); err != nil {
		return nil, nil, fmt.Errorf("failed to parse YAML in %s: %w", path, err)
	}
	if len(configs) == 0 {
		return nil, nil, fmt.Errorf("no modules defined in %s", path)
	}
	ordered, err := computeTopologicalOrder(configs)
	if err != nil {
		return nil, nil, err
	}
	return configs, ordered, nil
}

// computeTopologicalOrder validates module dependencies and returns a deterministic topological ordering.
// It rejects undefined dependencies, cycles, and any dependency on a no_tag module (which must be a leaf).
func computeTopologicalOrder(configs map[string]ModuleConfig) ([]string, error) {
	for mod, cfg := range configs {
		for _, dep := range cfg.Deps {
			depCfg, ok := configs[dep]
			if !ok {
				return nil, fmt.Errorf("module %q depends on %q, which is not defined in the dependencies map", mod, dep)
			}
			if depCfg.NoTag {
				return nil, fmt.Errorf("module %q depends on %q, which has no_tag enabled (no_tag modules must be leaf modules with no dependents)", mod, dep)
			}
		}
	}

	var ordered []string
	visited := make(map[string]bool)
	for len(visited) < len(configs) {
		var ready []string
		for mod, cfg := range configs {
			if visited[mod] {
				continue
			}
			allDepsVisited := true
			for _, dep := range cfg.Deps {
				if !visited[dep] {
					allDepsVisited = false
					break
				}
			}
			if allDepsVisited {
				ready = append(ready, mod)
			}
		}
		if len(ready) == 0 {
			return nil, fmt.Errorf("cycle detected in module dependencies")
		}
		sort.Strings(ready)
		for _, mod := range ready {
			visited[mod] = true
			ordered = append(ordered, mod)
		}
	}
	return ordered, nil
}

// Version represents a semantic version (vMajor.Minor.Patch).
type Version struct {
	Major int
	Minor int
	Patch int
	RC    string
}

var versionRegex = regexp.MustCompile(`^(?:(.*/))?v([0-9]+)\.([0-9]+)\.([0-9]+)(?:-(rc[0-9]+|[0-9a-zA-Z.-]+))?$`)

// ParseVersion parses a version string (e.g. "v0.28.7", "examples/v0.28.7", "v0.4.4-0.2026...").
func ParseVersion(s string) (Version, error) {
	s = strings.TrimSpace(s)
	matches := versionRegex.FindStringSubmatch(s)
	if matches == nil {
		return Version{}, fmt.Errorf("invalid version string: %q", s)
	}
	major, err := strconv.Atoi(matches[2])
	if err != nil {
		return Version{}, fmt.Errorf("invalid major version in %q: %w", s, err)
	}
	minor, err := strconv.Atoi(matches[3])
	if err != nil {
		return Version{}, fmt.Errorf("invalid minor version in %q: %w", s, err)
	}
	patch, err := strconv.Atoi(matches[4])
	if err != nil {
		return Version{}, fmt.Errorf("invalid patch version in %q: %w", s, err)
	}
	return Version{
		Major: major,
		Minor: minor,
		Patch: patch,
		RC:    matches[5],
	}, nil
}

// Semver returns the standard Go module version string (e.g. "v0.28.7").
func (v Version) Semver() string {
	if v.RC != "" {
		return fmt.Sprintf("v%d.%d.%d-%s", v.Major, v.Minor, v.Patch, v.RC)
	}
	return fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// TagName returns the full Git tag name with optional directory prefix (e.g. "examples/v0.28.7" or "v0.28.7").
func (v Version) TagName(dirPrefix string) string {
	return fmt.Sprintf("%sv%d.%d.%d", dirPrefix, v.Major, v.Minor, v.Patch)
}

// BumpMajor returns a new Version with incremented major version and minor/patch reset to 0.
func (v Version) BumpMajor() Version {
	return Version{
		Major: v.Major + 1,
		Minor: 0,
		Patch: 0,
	}
}

// BumpMinor returns a new Version with incremented minor version and patch reset to 0.
func (v Version) BumpMinor() Version {
	return Version{
		Major: v.Major,
		Minor: v.Minor + 1,
		Patch: 0,
	}
}

// BumpPatch returns a new Version with incremented patch version.
func (v Version) BumpPatch() Version {
	return Version{
		Major: v.Major,
		Minor: v.Minor,
		Patch: v.Patch + 1,
	}
}

// Bump returns a new Version with the specified part ("major", "minor", or "patch") incremented,
// resetting following parts to 0.
func (v Version) Bump(bumpType string) (Version, error) {
	switch strings.ToLower(strings.TrimSpace(bumpType)) {
	case "major":
		return v.BumpMajor(), nil
	case "minor":
		return v.BumpMinor(), nil
	case "patch":
		return v.BumpPatch(), nil
	default:
		return Version{}, fmt.Errorf("invalid tag bump type %q: must be \"major\", \"minor\", or \"patch\"", bumpType)
	}
}

// validateTagFlag checks that the -tag flag value is either empty (hash mode) or one of "major", "minor", "patch".
func validateTagFlag(tagFlag string) (string, error) {
	bumpType := strings.ToLower(strings.TrimSpace(tagFlag))
	switch bumpType {
	case "", "major", "minor", "patch":
		return bumpType, nil
	default:
		return "", fmt.Errorf("invalid -tag value %q: must be \"major\", \"minor\", or \"patch\"", tagFlag)
	}
}

// LessThan returns true if v is semantically less than other.
func (v Version) LessThan(other Version) bool {
	if v.Major != other.Major {
		return v.Major < other.Major
	}
	if v.Minor != other.Minor {
		return v.Minor < other.Minor
	}
	if v.Patch != other.Patch {
		return v.Patch < other.Patch
	}
	if v.RC != "" && other.RC == "" {
		return true
	}
	return false
}

// IsZero returns true if v is uninitialized.
func (v Version) IsZero() bool {
	return v.Major == 0 && v.Minor == 0 && v.Patch == 0 && v.RC == ""
}

func main() {
	flag.Parse()

	if strings.TrimSpace(*flagDeps) == "" {
		fmt.Fprintln(os.Stderr, "Error: -deps flag is required (path to YAML dependency mapping file, e.g. -deps=./cmd/update_deps/gomlx.yaml)")
		flag.Usage()
		os.Exit(1)
	}

	var err error
	moduleConfigs, moduleDirs, err = loadModuleDeps(*flagDeps)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading dependencies: %v\n", err)
		os.Exit(1)
	}

	bumpType, err := validateTagFlag(*flagTag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("Starting dependency update process...")
	fmt.Printf("Deps config: %s (%d modules)\n", *flagDeps, len(moduleDirs))
	if bumpType != "" {
		fmt.Printf("Mode: Tag-based version bumping (-tag=%s)\n", bumpType)
	} else {
		fmt.Println("Mode: Commit hash-based updating")
	}
	if *flagForce {
		fmt.Println("FORCE ENABLED: Versions will be bumped even if modules have not changed.")
	}
	if *flagDryRun {
		fmt.Println("DRY-RUN ENABLED: No commits, tags, or pushes will be performed.")
	}
	fmt.Println("============================================")

	rootDir, err := os.Getwd()
	if err != nil {
		fmt.Printf("Error getting current directory: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf(" - Root directory: %s\n", rootDir)

	fmt.Println(" - Checking git status of all repositories...")
	if err := checkGitStatus(rootDir); err != nil {
		fmt.Printf("\nPre-flight check failed:\n  %v\n\nAborting.\n", err)
		os.Exit(1)
	}
	fmt.Println(" - All repositories clean, on 'main', and up to date with remote.")
	fmt.Println("============================================")

	if err := updateAllModules(rootDir, bumpType); err != nil {
		fmt.Printf("\nProcess failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("\nDone updating all modules.")
	fmt.Println(renderSummaryTable(moduleResults))
}

// renderSummaryTable formats a summary table of module results using github.com/charmbracelet/lipgloss/table.
func renderSummaryTable(results []ModuleResult) string {
	t := table.New().
		Border(lipgloss.NormalBorder()).
		BorderStyle(lipgloss.NewStyle().Foreground(lipgloss.Color("238"))).
		Headers("Module", "Tag / Commit", "Updated").
		StyleFunc(func(row, col int) lipgloss.Style {
			s := lipgloss.NewStyle().Padding(0, 1)
			if row == table.HeaderRow {
				return s.Bold(true).Align(lipgloss.Center)
			}
			if col == 2 {
				return s.Align(lipgloss.Center)
			}
			return s
		})

	for _, res := range results {
		checkbox := "☐"
		if res.Updated {
			checkbox = "☑"
		}
		t.Row(res.ModuleName, res.TagOrHash, checkbox)
	}

	return t.String()
}

// getRepoAndPrefix returns the root git repository directory name and the tag prefix within it.
func getRepoAndPrefix(dir string) (string, string) {
	parts := strings.Split(dir, "/")
	repoDir := parts[0]
	if len(parts) == 1 {
		return repoDir, ""
	}
	subDir := strings.Join(parts[1:], "/")
	return repoDir, subDir + "/"
}

// getUniqueRepos returns the list of unique git repository directories from moduleDirs.
func getUniqueRepos() []string {
	seen := make(map[string]bool)
	var repos []string
	for _, dir := range moduleDirs {
		repo, _ := getRepoAndPrefix(dir)
		if !seen[repo] {
			seen[repo] = true
			repos = append(repos, repo)
		}
	}
	return repos
}

// getSubmodulePaths returns relative subdirectory paths of any submodules in the given repo.
func getSubmodulePaths(repoDir string) []string {
	var submodules []string
	for _, dir := range moduleDirs {
		repo, prefix := getRepoAndPrefix(dir)
		if repo == repoDir && prefix != "" {
			submodules = append(submodules, strings.TrimSuffix(prefix, "/"))
		}
	}
	return submodules
}

// checkGitStatus validates that all repositories are on 'main', clean, and up to date with remote.
func checkGitStatus(rootDir string) error {
	repos := getUniqueRepos()
	for _, repo := range repos {
		absRepo := filepath.Join(rootDir, repo)
		if _, err := os.Stat(absRepo); os.IsNotExist(err) {
			return fmt.Errorf("repository %s does not exist at %s", repo, absRepo)
		}

		// 1. Check branch is 'main'
		branch, err := runGitOutput(absRepo, "branch", "--show-current")
		if err != nil {
			return fmt.Errorf("failed to get current branch for %s: %w", repo, err)
		}
		branch = strings.TrimSpace(branch)
		if branch != "main" {
			return fmt.Errorf("repository %s is on branch %q, expected \"main\"", repo, branch)
		}

		// 2. Check uncommitted changes or untracked files
		status, err := runGitOutput(absRepo, "status", "--porcelain")
		if err != nil {
			return fmt.Errorf("failed to check git status for %s: %w", repo, err)
		}
		if strings.TrimSpace(status) != "" {
			return fmt.Errorf("repository %s has uncommitted changes or untracked files:\n%s", repo, status)
		}

		// 3. Pull from remote
		fmt.Printf("   - Pulling %s...\n", repo)
		if err := runCommand(absRepo, "git", "pull", "--ff-only"); err != nil {
			return fmt.Errorf("failed to git pull in %s: %w", repo, err)
		}

		// 4. Check if ahead of remote (unpushed commits)
		ahead, err := runGitOutput(absRepo, "rev-list", "origin/main..HEAD", "--count")
		if err != nil {
			return fmt.Errorf("failed to check unpushed commits for %s: %w", repo, err)
		}
		if aheadCount, _ := strconv.Atoi(strings.TrimSpace(ahead)); aheadCount > 0 {
			return fmt.Errorf("repository %s has %d unpushed commit(s) on main; please push first", repo, aheadCount)
		}
	}
	return nil
}

// updateAllModules iterates through all defined module directories and updates them.
func updateAllModules(rootDir, bumpType string) error {
	moduleHashes = make(map[string]string)
	moduleTags = make(map[string]Version)
	repoVersions = make(map[string]Version)
	repoBumped = make(map[string]bool)
	moduleResults = nil
	managedModules = collectManagedModules(rootDir, moduleDirs)

	for _, dir := range moduleDirs {
		absDir := filepath.Join(rootDir, dir)
		if _, err := os.Stat(absDir); os.IsNotExist(err) {
			fmt.Printf(">>> Warning: Directory %s not found, skipping.\n", dir)
			continue
		}

		fmt.Printf(">>> Processing %s...\n", dir)
		var err error
		if bumpType != "" {
			err = processDirectoryTag(rootDir, dir, bumpType)
		} else {
			err = processDirectoryHash(rootDir, dir)
		}
		if err != nil {
			return fmt.Errorf("failed to process directory %s: %w", dir, err)
		}
		fmt.Println("--------------------------------------------")
	}
	return nil
}

// processDirectoryHash handles the hash-based update logic for a single module directory.
func processDirectoryHash(rootDir, dir string) error {
	absDir := filepath.Join(rootDir, dir)

	moduleName, err := getModuleName(absDir)
	if err != nil {
		return err
	}
	fmt.Printf("    Module: %s\n", moduleName)

	var updated bool
	if len(moduleConfigs[dir].Deps) > 0 {
		var err error
		updated, err = updateDependenciesHash(absDir, moduleName)
		if err != nil {
			return err
		}
	} else {
		fmt.Printf("    Assuming %s is up-to-date (root module).\n", moduleName)
	}

	hash, err := getLatestHash(absDir)
	if err != nil {
		return err
	}
	moduleHashes[moduleName] = hash
	fmt.Printf("    Current hash for %s: %s\n", moduleName, hash)

	moduleResults = append(moduleResults, ModuleResult{
		ModuleName: moduleName,
		TagOrHash:  hash,
		Updated:    updated,
	})

	return nil
}

// processDirectoryTag handles the tag-based update and version bumping logic for a single module.
func processDirectoryTag(rootDir, dir, bumpType string) error {
	absDir := filepath.Join(rootDir, dir)
	repoDir, tagPrefix := getRepoAndPrefix(dir)
	absRepoDir := filepath.Join(rootDir, repoDir)

	moduleName, err := getModuleName(absDir)
	if err != nil {
		return err
	}
	fmt.Printf("    Module: %s\n", moduleName)

	// Modules with no_tag still have their dependencies updated to the latest tagged versions
	// (and committed/pushed if changed), but are never tagged and never bump repoVersions.
	if moduleConfigs[dir].NoTag {
		depsUpdated, err := updateDependenciesTag(absDir, moduleName)
		if err != nil {
			return err
		}
		fmt.Println("    Tag status: [skipped] (no_tag)")
		moduleResults = append(moduleResults, ModuleResult{
			ModuleName: moduleName,
			TagOrHash:  "(no tag)",
			Updated:    depsUpdated,
		})
		return nil
	}

	// Ensure we know the baseline repo version
	if _, ok := repoVersions[repoDir]; !ok {
		repoVer, err := getLatestRepoVersion(absRepoDir)
		if err != nil {
			return fmt.Errorf("failed to get repo version for %s: %w", repoDir, err)
		}
		repoVersions[repoDir] = repoVer
	}

	latestModuleTag, hasModuleTag, err := getLatestModuleTag(absRepoDir, tagPrefix)
	if err != nil {
		return fmt.Errorf("failed to get latest tag for %s: %w", dir, err)
	}

	var hasCommits bool
	if hasModuleTag {
		fmt.Printf("    Current tag: %s\n", latestModuleTag.TagName(tagPrefix))
		hasCommits, err = hasCommitsSinceTag(absRepoDir, dir, tagPrefix, latestModuleTag.TagName(tagPrefix))
		if err != nil {
			return err
		}
	} else {
		fmt.Printf("    Current tag: [none]\n")
		hasCommits = true
	}

	// Update dependencies
	depsUpdated, err := updateDependenciesTag(absDir, moduleName)
	if err != nil {
		return err
	}

	// Determine if we need to tag/bump
	needsBump := *flagForce || depsUpdated || hasCommits || !hasModuleTag || repoBumped[repoDir]

	if needsBump {
		if !repoBumped[repoDir] {
			if !*flagForce && !hasModuleTag && tagPrefix != "" {
				// Submodule with no previous tag adopts the current repo version
			} else if !*flagForce && hasModuleTag && latestModuleTag.LessThan(repoVersions[repoDir]) {
				// Submodule lagging behind adopts current repo version
			} else {
				effectiveBump := bumpType
				if effectiveBump == "major" && moduleConfigs[dir].NoMajor {
					effectiveBump = "minor"
				}
				bumped, err := repoVersions[repoDir].Bump(effectiveBump)
				if err != nil {
					return err
				}
				repoVersions[repoDir] = bumped
			}
			repoBumped[repoDir] = true
		}

		curVer := repoVersions[repoDir]
		fullTag := curVer.TagName(tagPrefix)

		if hasModuleTag {
			fmt.Printf("    Tag status: %s -> BUMPED to %s\n", latestModuleTag.TagName(tagPrefix), fullTag)
		} else {
			fmt.Printf("    Tag status: [none] -> CREATED %s\n", fullTag)
		}

		if _, err := prependChangelogHeader(absDir, curVer); err != nil {
			return err
		}

		if !*flagDryRun {
			if err := runCommand(absRepoDir, "git", "tag", fullTag); err != nil {
				return fmt.Errorf("failed to create tag %s: %w", fullTag, err)
			}
			if err := runCommand(absRepoDir, "git", "push", "origin", fullTag); err != nil {
				return fmt.Errorf("failed to push tag %s: %w", fullTag, err)
			}
		} else {
			fmt.Printf("    (dry-run) Would tag %s and push origin %s\n", fullTag, fullTag)
		}

		moduleTags[moduleName] = curVer
		moduleResults = append(moduleResults, ModuleResult{
			ModuleName: moduleName,
			TagOrHash:  curVer.Semver(),
			Updated:    true,
		})
	} else {
		curVer := repoVersions[repoDir]
		fmt.Printf("    Tag status: %s -> KEPT\n", latestModuleTag.TagName(tagPrefix))
		moduleTags[moduleName] = curVer
		moduleResults = append(moduleResults, ModuleResult{
			ModuleName: moduleName,
			TagOrHash:  curVer.Semver(),
			Updated:    false,
		})
	}

	return nil
}

// GomlxDep represents a Go module dependency path and required version.
type GomlxDep struct {
	Path    string
	Version string
}

// findGomlxDependenciesWithVersions parses go.mod and returns required dependencies with their versions.
func findGomlxDependenciesWithVersions(dir string) ([]GomlxDep, error) {
	goModPath := filepath.Join(dir, "go.mod")
	file, err := os.Open(goModPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", goModPath, err)
	}
	defer file.Close()

	var deps []GomlxDep
	seen := make(map[string]bool)
	inRequireBlock := false
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if inRequireBlock {
			if line == ")" {
				inRequireBlock = false
				continue
			}
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				depPath := strings.Trim(parts[0], "\"'")
				depVer := strings.Trim(parts[1], "\"'")
				if !seen[depPath] {
					deps = append(deps, GomlxDep{Path: depPath, Version: depVer})
					seen[depPath] = true
				}
			}
			continue
		}
		if strings.HasPrefix(line, "require") {
			rest := strings.TrimSpace(strings.TrimPrefix(line, "require"))
			if strings.HasPrefix(rest, "(") {
				inRequireBlock = true
				continue
			}
			parts := strings.Fields(rest)
			if len(parts) >= 2 {
				depPath := strings.Trim(parts[0], "\"'")
				depVer := strings.Trim(parts[1], "\"'")
				if !seen[depPath] {
					deps = append(deps, GomlxDep{Path: depPath, Version: depVer})
					seen[depPath] = true
				}
			}
		}
	}
	return deps, scanner.Err()
}

// updateDependenciesTag updates gomlx dependencies to their target versions in moduleTags.
func updateDependenciesTag(dir, moduleName string) (bool, error) {
	deps, err := findGomlxDependenciesWithVersions(dir)
	if err != nil {
		return false, err
	}

	depsModified := false
	for _, dep := range deps {
		if targetVer, ok := moduleTags[dep.Path]; ok {
			targetSemver := targetVer.Semver()
			if dep.Version != targetSemver {
				fmt.Printf("    Updating dependency %s from %s to %s\n", dep.Path, dep.Version, targetSemver)
				depsModified = true
				if !*flagDryRun {
					if err := runGoGet(dir, dep.Path, targetSemver); err != nil {
						return false, err
					}
				} else {
					fmt.Printf("    (dry-run) Would run go get %s@%s\n", dep.Path, targetSemver)
				}
			}
		}
	}

	if *flagDryRun {
		return depsModified, nil
	}

	// Run go mod tidy
	fmt.Println("    Running go mod tidy...")
	if err := runGoModTidy(dir); err != nil {
		return false, fmt.Errorf("failed to run go mod tidy: %w", err)
	}

	// Commit and push changes if any
	changed, err := hasGoModChanges(dir)
	if err != nil {
		return false, err
	}

	if changed {
		fmt.Println("    Changes detected, committing and pushing...")
		if err := commitAndPush(dir, moduleName); err != nil {
			return false, err
		}
		return true, nil
	}

	fmt.Println("    No changes in go.mod/go.sum.")
	return false, nil
}

// getLatestRepoVersion finds the highest semver tag in the repository matching "v*".
func getLatestRepoVersion(absRepoDir string) (Version, error) {
	tagsStr, err := runGitOutput(absRepoDir, "tag", "-l", "v*")
	if err != nil {
		return Version{}, err
	}
	var highest Version
	scanner := bufio.NewScanner(strings.NewReader(tagsStr))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if v, err := ParseVersion(line); err == nil {
			if highest.IsZero() || highest.LessThan(v) {
				highest = v
			}
		}
	}
	if highest.IsZero() {
		return Version{Major: 0, Minor: 1, Patch: 0}, nil
	}
	return highest, nil
}

// getLatestModuleTag finds the highest semver tag for a specific module directory prefix (e.g. "examples/v*").
func getLatestModuleTag(absRepoDir, tagPrefix string) (Version, bool, error) {
	pattern := tagPrefix + "v*"
	tagsStr, err := runGitOutput(absRepoDir, "tag", "-l", pattern)
	if err != nil {
		return Version{}, false, err
	}
	var highest Version
	found := false
	scanner := bufio.NewScanner(strings.NewReader(tagsStr))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if v, err := ParseVersion(line); err == nil {
			if !found || highest.LessThan(v) {
				highest = v
				found = true
			}
		}
	}
	return highest, found, nil
}

// hasCommitsSinceTag checks if there are commits in the module since the given tag, excluding submodules if applicable.
func hasCommitsSinceTag(absRepoDir, dir, tagPrefix string, lastTag string) (bool, error) {
	repoDir, _ := getRepoAndPrefix(dir)
	var gitArgs []string

	if tagPrefix == "" {
		gitArgs = []string{"log", lastTag + "..HEAD", "--oneline", "--", "."}
		for _, sub := range getSubmodulePaths(repoDir) {
			gitArgs = append(gitArgs, fmt.Sprintf(":(exclude)%s", sub))
		}
	} else {
		subPath := strings.TrimSuffix(tagPrefix, "/")
		gitArgs = []string{"log", lastTag + "..HEAD", "--oneline", "--", subPath}
	}

	out, err := runGitOutput(absRepoDir, gitArgs...)
	if err != nil {
		return false, fmt.Errorf("failed to run git log: %w", err)
	}
	return strings.TrimSpace(out) != "", nil
}

// getModuleName extracts the module name from the go.mod file in the given directory.
func getModuleName(dir string) (string, error) {
	goModPath := filepath.Join(dir, "go.mod")
	file, err := os.Open(goModPath)
	if err != nil {
		return "", fmt.Errorf("failed to open %s: %w", goModPath, err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "module ") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				return parts[1], nil
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("error reading %s: %w", goModPath, err)
	}

	return "", fmt.Errorf("could not find module name in %s", goModPath)
}

// updateDependenciesHash identifies and updates internal gomlx dependencies using commit hashes.
func updateDependenciesHash(dir, moduleName string) (bool, error) {
	deps, err := findGomlxDependenciesWithVersions(dir)
	if err != nil {
		return false, err
	}

	if *flagDryRun {
		depsModified := false
		for _, dep := range deps {
			if hash, ok := moduleHashes[dep.Path]; ok {
				shortHash := hash
				if len(shortHash) > 12 {
					shortHash = shortHash[:12]
				}
				if !strings.HasSuffix(dep.Version, shortHash) {
					fmt.Printf("    (dry-run) Would run go get %s@%s (current: %s)\n", dep.Path, hash, dep.Version)
					depsModified = true
				}
			}
		}
		return depsModified, nil
	}

	for _, dep := range deps {
		if hash, ok := moduleHashes[dep.Path]; ok {
			fmt.Printf("    Updating dependency %s to %s\n", dep.Path, hash)
			if err := runGoGet(dir, dep.Path, hash); err != nil {
				return false, err
			}
		}
	}

	// Always run go mod tidy
	fmt.Println("    Running go mod tidy...")
	if err := runGoModTidy(dir); err != nil {
		return false, fmt.Errorf("failed to run go mod tidy: %w", err)
	}

	// Commit and push changes if any
	changed, err := hasGoModChanges(dir)
	if err != nil {
		return false, err
	}

	if changed {
		fmt.Println("    Changes detected, committing and pushing...")
		if err := commitAndPush(dir, moduleName); err != nil {
			return false, err
		}
		return true, nil
	}

	fmt.Println("    No changes in go.mod/go.sum.")
	return false, nil
}

// collectManagedModules reads the Go module path from each existing directory in dirs
// and returns a sorted, deduplicated list of module path prefixes suitable for
// GONOPROXY and GONOSUMDB. Sub-module paths already covered by a parent module prefix
// are omitted.
func collectManagedModules(rootDir string, dirs []string) []string {
	var mods []string
	seen := make(map[string]bool)
	for _, dir := range dirs {
		absDir := filepath.Join(rootDir, dir)
		modName, err := getModuleName(absDir)
		if err != nil || modName == "" || seen[modName] {
			continue
		}
		seen[modName] = true
		mods = append(mods, modName)
	}
	sort.Strings(mods)
	return pruneCoveredModulePrefixes(mods)
}

// pruneCoveredModulePrefixes removes paths from a sorted slice that are already
// matched as a subpath of an earlier prefix (e.g. "a/b/sub" when "a/b" is present).
func pruneCoveredModulePrefixes(sortedMods []string) []string {
	var result []string
	for _, mod := range sortedMods {
		covered := false
		for _, prev := range result {
			if mod == prev || strings.HasPrefix(mod, prev+"/") {
				covered = true
				break
			}
		}
		if !covered {
			result = append(result, mod)
		}
	}
	return result
}

// mergeGoPatternList appends any new patterns not already present in existing
// (a comma-separated Go glob list such as GONOPROXY or GONOSUMDB).
func mergeGoPatternList(existing string, patterns []string) string {
	var merged []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(existing, ",") {
		p := strings.TrimSpace(part)
		if p == "" || p == "none" || seen[p] {
			continue
		}
		seen[p] = true
		merged = append(merged, p)
	}
	for _, part := range patterns {
		p := strings.TrimSpace(part)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		merged = append(merged, p)
	}
	return strings.Join(merged, ",")
}

// readBaseGoEnv returns the effective GONOPROXY and GONOSUMDB values configured
// in the current Go environment (including GOPRIVATE inheritance and `go env -w`).
func readBaseGoEnv() (goNoProxy, goNoSumDB string) {
	cmd := exec.Command("go", "env", "-json", "GONOPROXY", "GONOSUMDB")
	out, err := cmd.Output()
	if err == nil {
		var env struct {
			GoNoProxy string `json:"GONOPROXY"`
			GoNoSumDB string `json:"GONOSUMDB"`
		}
		if err := json.Unmarshal(out, &env); err == nil {
			return env.GoNoProxy, env.GoNoSumDB
		}
	}
	goPrivate := os.Getenv("GOPRIVATE")
	goNoProxy = os.Getenv("GONOPROXY")
	if goNoProxy == "" {
		goNoProxy = goPrivate
	}
	goNoSumDB = os.Getenv("GONOSUMDB")
	if goNoSumDB == "" {
		goNoSumDB = goPrivate
	}
	return goNoProxy, goNoSumDB
}

// managedGoEnv builds GONOPROXY and GONOSUMDB environment overrides covering
// all managed modules (plus any extraModules) while preserving existing Go settings.
// Bypassing proxy.golang.org and sum.golang.org for managed modules prevents 404
// failures right after pushing new commits or tags before caches/indexes catch up.
func managedGoEnv(extraModules ...string) []string {
	all := make([]string, 0, len(managedModules)+len(extraModules))
	all = append(all, managedModules...)
	all = append(all, extraModules...)
	sort.Strings(all)
	patterns := pruneCoveredModulePrefixes(all)
	if len(patterns) == 0 {
		return nil
	}
	baseNoProxy, baseNoSumDB := readBaseGoEnv()
	return []string{
		"GONOPROXY=" + mergeGoPatternList(baseNoProxy, patterns),
		"GONOSUMDB=" + mergeGoPatternList(baseNoSumDB, patterns),
	}
}

// runGoGet executes 'go get <dep>@<target>' bypassing proxy.golang.org and
// sum.golang.org for managed modules so freshly pushed tags/commits resolve directly.
func runGoGet(dir, dep, target string) error {
	targetSpec := fmt.Sprintf("%s@%s", dep, target)
	return runCommandWithEnv(dir, managedGoEnv(dep), "go", "get", targetSpec)
}

// runGoModTidy executes 'go mod tidy' bypassing proxy.golang.org and
// sum.golang.org for managed modules.
func runGoModTidy(dir string) error {
	return runCommandWithEnv(dir, managedGoEnv(), "go", "mod", "tidy")
}

// hasGoModChanges checks if go.mod or go.sum have uncommitted changes.
func hasGoModChanges(dir string) (bool, error) {
	cmd := exec.Command("git", "diff", "--exit-code", "--", "go.mod", "go.sum")
	cmd.Dir = dir
	err := cmd.Run()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return true, nil
		}
		return false, fmt.Errorf("failed to check git diff: %w", err)
	}
	return false, nil
}

// hasChangelogVersionHeader reports whether trimmed changelog text already starts
// with a Markdown heading for verStr (e.g. "## v1.0.0 - 2027-01-01" or "# v0.29.0, 2026-11-28").
func hasChangelogVersionHeader(trimmed, verStr string) bool {
	firstLine, _, _ := strings.Cut(trimmed, "\n")
	firstLine = strings.TrimRight(firstLine, "\r")
	for _, h := range []string{"## ", "# "} {
		prefix := h + verStr
		if strings.HasPrefix(firstLine, prefix) {
			rest := firstLine[len(prefix):]
			return rest == "" || rest[0] == ',' || rest[0] == ' ' || rest[0] == ':' || rest[0] == '-'
		}
	}
	return false
}

// prependChangelogHeader prepends "# vX.Y.Z, YYYY-MM-DD" to docs/CHANGELOG.md in dir
// (if present and not already headed with that version), committing and pushing the change
// before the tag is created. Returns true if the changelog was (or would be in dry-run) updated.
func prependChangelogHeader(dir string, ver Version) (bool, error) {
	changelogRel := filepath.Join("docs", "CHANGELOG.md")
	changelogPath := filepath.Join(dir, changelogRel)

	info, err := os.Stat(changelogPath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to stat %s: %w", changelogPath, err)
	}
	if info.IsDir() {
		return false, nil
	}

	contentBytes, err := os.ReadFile(changelogPath)
	if err != nil {
		return false, fmt.Errorf("failed to read %s: %w", changelogPath, err)
	}

	verStr := ver.Semver()
	trimmed := strings.TrimLeft(string(contentBytes), "\r\n")
	if hasChangelogVersionHeader(trimmed, verStr) {
		fmt.Printf("    %s already has header for %s, skipping.\n", changelogRel, verStr)
		return false, nil
	}

	headerLine := fmt.Sprintf("## %s - %s", verStr, nowFunc().Format("2006-01-02"))
	if *flagDryRun {
		fmt.Printf("    (dry-run) Would prepend %q to %s, commit, and push\n", headerLine, changelogRel)
		return true, nil
	}

	var updated string
	if trimmed == "" {
		updated = headerLine + "\n"
	} else {
		updated = headerLine + "\n\n" + trimmed
	}
	if err := os.WriteFile(changelogPath, []byte(updated), info.Mode().Perm()); err != nil {
		return false, fmt.Errorf("failed to write %s: %w", changelogPath, err)
	}

	fmt.Printf("    Updated %s with %q, committing and pushing...\n", changelogRel, headerLine)
	if err := commitAndPushFiles(dir, fmt.Sprintf("Update %s for %s.", changelogRel, verStr), changelogRel); err != nil {
		return false, err
	}
	return true, nil
}

// commitAndPush commits changes to go.mod/go.sum and pushes them to the remote.
func commitAndPush(dir, moduleName string) error {
	files := []string{"go.mod"}
	if _, err := os.Stat(filepath.Join(dir, "go.sum")); err == nil {
		files = append(files, "go.sum")
	}
	return commitAndPushFiles(dir, "Updated dependencies.", files...)
}

// commitAndPushFiles stages the specified files, commits them with msg, and pushes to origin main.
func commitAndPushFiles(dir, msg string, files ...string) error {
	addArgs := append([]string{"add"}, files...)
	if err := runCommand(dir, "git", addArgs...); err != nil {
		return fmt.Errorf("failed to git add: %w", err)
	}
	if err := runCommand(dir, "git", "commit", "-m", msg); err != nil {
		return fmt.Errorf("failed to git commit: %w", err)
	}
	if err := runCommand(dir, "git", "push", "origin", "main"); err != nil {
		return fmt.Errorf("failed to git push: %w", err)
	}
	return nil
}

// getLatestHash retrieves the current commit hash (HEAD) of the git repository in dir.
func getLatestHash(dir string) (string, error) {
	output, err := runGitOutput(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("failed to get latest hash for %s: %w", dir, err)
	}
	return strings.TrimSpace(output), nil
}

// runGitOutput runs a git command and returns trimmed stdout as string.
func runGitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command(nameGit(), args...)
	cmd.Dir = dir
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s in %s failed: %w", strings.Join(args, " "), dir, err)
	}
	return string(output), nil
}

func nameGit() string {
	return "git"
}

// runCommand is a helper to execute a shell command in a specific directory.
func runCommand(dir string, name string, args ...string) error {
	return runCommandWithEnv(dir, nil, name, args...)
}

// runCommandWithEnv executes a command with additional environment variables.
func runCommandWithEnv(dir string, extraEnv []string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	if len(extraEnv) > 0 {
		cmd.Env = append(cmd.Env, extraEnv...)
	}
	return cmd.Run()
}
