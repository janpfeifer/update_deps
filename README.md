# `update_deps` — Multi-Repository & Sub-Module Go Dependency Updater

`update_deps` is a command-line tool that automates updating inter-dependent Go modules across multiple Git repositories (and sub-modules within repositories) in topological order.

When developing a project split across several repositories and Go sub-modules (such as GoMLX), changes in a foundational module require cascading `go get` updates, `go mod tidy` runs, commits, tags, and pushes across all downstream modules in dependency order. `update_deps` automates this entire workflow safely and reproducibly.

---

## Features

1. **Topological Dependency Resolution**: Reads a YAML dependency graph (`-deps`) and computes a deterministic topological order so every upstream dependency is updated, committed, and tagged before any downstream module that depends on it.
2. **Pre-Flight Git Safety Checks**: Before making any modifications, verifies that every repository:
   - Exists on disk,
   - Is checked out on the `main` branch,
   - Has a clean working tree (no uncommitted changes or untracked files),
   - Pulls the latest changes cleanly (`git pull --ff-only`), and
   - Has no unpushed commits ahead of `origin/main`.
3. **Two Update Modes**:
   - **Commit Hash Mode (default)**: Updates downstream modules to the latest `HEAD` commit hash of each upstream dependency (`go get <module>@<commit>`), runs `go mod tidy`, and commits/pushes any resulting `go.mod`/`go.sum` changes.
   - **Semantic Version Tag Mode (`-tag=patch|minor|major`)**: Updates downstream modules to tagged semantic versions, bumps the version (`patch`, `minor`, or `major`) of any module that has new commits or updated dependencies (or all modules when `-force` is set), prepends a `## vX.Y.Z - YYYY-MM-DD` section header to `docs/CHANGELOG.md` (if present in the module) before tagging, and creates and pushes the new Git tags.
   - In both modes, `update_deps` automatically appends all managed module paths to `GONOPROXY` and `GONOSUMDB` (preserving any user-configured `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB` patterns) when running `go get` and `go mod tidy`, so freshly pushed commits and tags resolve directly from Git without failing on `proxy.golang.org` or `sum.golang.org` propagation delays while still verifying third-party dependencies normally.
4. **Go Sub-Module Support**: Properly handles repositories containing multiple `go.mod` files (root module + sub-modules in subdirectories), including path-scoped commit detection, prefixed Git tags, and unified per-repository version numbers.
5. **Dry-Run Preview (`-dry` / `-dry-run`)**: Simulates the full update cascade and version bumps without modifying `go.mod`, committing, tagging, or pushing.
6. **Summary Table**: Prints a formatted terminal summary table (using [`github.com/charmbracelet/lipgloss/table`](https://pkg.go.dev/github.com/charmbracelet/lipgloss/table)) at the end of execution showing each module's full Go module path, resulting tag or commit hash, and whether it was updated (`☑` or `☐`).

---

## How Sub-Modules in Go Repositories Are Handled

Go supports hosting multiple modules inside a single Git repository by placing additional `go.mod` files in subdirectories. `update_deps` distinguishes between root modules and sub-modules automatically based on the directory key in the YAML configuration:

- **Root module**: A single path segment (e.g., `gomlx`, `go-xla`, `compute-onnx`) corresponds to the root of a Git repository.
- **Sub-module**: A multi-segment path (e.g., `gomlx/examples`, `go-xla/cmd/pjrt_installer`, `compute-onnx/cmd/onnxruntime_installer`) corresponds to a sub-module inside the root repository (`gomlx`, `go-xla`, `compute-onnx`).

### 1. Prefixed Git Tags
Following the [Go Modules tagging convention](https://go.dev/wiki/Modules#publishing-a-release), tags for sub-modules include their relative subdirectory prefix:
- Root module `gomlx` (`github.com/gomlx/gomlx`) uses tags of the form `v0.28.9`.
- Sub-module `gomlx/examples` (`github.com/gomlx/gomlx/examples`) uses Git tags of the form `examples/v0.28.9` in the `gomlx` repository, while its Go module version in `go.mod` is `v0.28.9`.

### 2. Path-Scoped Commit Detection
To determine whether a module has changed since its last tag:
- **For a root module** (e.g., `gomlx`), `update_deps` checks `git log <lastTag>..HEAD` across the repository **excluding** all sub-module directories (`:(exclude)examples`, etc.). Commits that only touch a sub-module do not needlessly trigger a version bump of the root module.
- **For a sub-module** (e.g., `gomlx/examples`), `update_deps` checks `git log <lastTag>..HEAD -- examples`, inspecting only commits that touched files inside that sub-module's directory.

### 3. Unified Repository Versioning
All modules within the same Git repository share a single canonical repository version (`repoVersions[repo]`):
- If the root module is bumped during a run (e.g., from `v0.28.9` to `v0.29.0`), `repoBumped[repo]` is marked `true`, and sub-modules in the same repository adopt that bumped version (`examples/v0.29.0`) rather than bumping the repository version a second time.
- If a sub-module was previously lagging behind the root repository version (or had no prior tag), it adopts the current repository version when updated.
- If the root module had no changes, but a sub-module has new commits or updated dependencies and was already at the repository's version, the repository version is bumped once and applied to the sub-module.

### 4. Untagged Internal Leaf Modules (`no_tag: true`)
Internal helper or generator sub-modules that end-users do not import or install can be marked with `no_tag: true` using the mapping form in the YAML config:

```yaml
go-huggingface/modeltests/internal/generators/yzma:
  deps:
    - go-huggingface
  no_tag: true
```

- In `-tag` mode (including with `-force`), `update_deps` still updates the module's dependencies to the latest tagged versions, runs `go mod tidy`, and commits/pushes any `go.mod`/`go.sum` changes, but **never creates or pushes Git tags** and **never bumps the parent repository's version**.
- `no_tag: true` modules **must be leaf modules**: if any other module depends on a `no_tag` module, `update_deps` fails with a configuration error.
- Commits inside a `no_tag` sub-module directory remain excluded from the parent root module's change detection (`:(exclude)<subdir>`), so updating a `no_tag` sub-module does not trigger a version bump on its parent repository.

### 5. Pre-`v1` Modules (`no_major: true`)
Modules that should remain on `v0.x` during a coordinated `-tag=major` bump (such as `ollame`) can set `no_major: true`:

```yaml
ollame:
  deps:
    - gomlx
  no_major: true
```

- When `-tag=major` is requested, `update_deps` downgrades that module's bump from `"major"` to `"minor"` (e.g., `v0.1.5` → `v0.2.0`) while still updating its `go.mod` dependencies to the newly tagged `v1.0.0` upstream modules.

---

## Usage

### Flags

| Flag | Description |
| :--- | :--- |
| `-deps <path>` | **(Required)** Path to the YAML file mapping module directories to their dependencies. |
| `-tag <type>` | Update dependencies using semantic version tags and bump versions where needed. `<type>` must be `"patch"`, `"minor"`, or `"major"`. Bumping `"major"` resets minor and patch to `0`; bumping `"minor"` resets patch to `0`. If omitted, updates use commit hashes. |
| `-force` | In `-tag` mode, force a version bump on all modules even if neither the module nor its dependencies have changed. Useful when cutting a coordinated `"minor"` or `"major"` release across all repositories. |
| `-dry-run`, `-dry` | Preview all dependency updates and version bumps without modifying files, committing, tagging, or pushing. |

### Examples

```bash
# Preview a patch version bump across all GoMLX modules (dry-run):
go run ./cmd/update_deps -deps=./cmd/update_deps/gomlx.yaml -tag=patch -dry

# Update all modules to the latest HEAD commit hashes:
go run ./cmd/update_deps -deps=./cmd/update_deps/gomlx.yaml

# Bump patch versions for changed modules and their dependents:
go run ./cmd/update_deps -deps=./cmd/update_deps/gomlx.yaml -tag=patch

# Force a minor version bump across all modules (e.g. v0.28.9 -> v0.29.0):
go run ./cmd/update_deps -deps=./cmd/update_deps/gomlx.yaml -tag=minor -force
```

### Example Summary Output

At the end of execution, `update_deps` prints a summary table:

```text
┌──────────────────────────┬──────────────┬─────────┐
│          Module          │ Tag / Commit │ Updated │
├──────────────────────────┼──────────────┼─────────┤
│ github.com/gomlx/compute │ v0.1.25      │    ☐    │
│ github.com/gomlx/go-xla  │ v0.5.0       │    ☑    │
│ github.com/gomlx/gomlx   │ v0.29.0      │    ☑    │
└──────────────────────────┴──────────────┴─────────┘
```

---

## Dependency Configuration Example (`gomlx.yaml`)

The `-deps` flag accepts a YAML file where each top-level key is a module directory path relative to the workspace root. Its value is either:
- A shorthand list of local module directory paths it depends on, or
- A mapping with `deps` (list of dependency paths) and optional settings (`no_tag: true`):

```yaml
# GoMLX module dependency mapping for update_deps.
# Each key is a module directory path (relative to the workspace root).
# Its value is either a list of module directories it depends on, or a mapping
# with "deps" (list of dependencies) and optional settings such as "no_tag: true"
# for leaf modules whose dependencies are updated without creating git tags.

compute: []

go-xla:
  - compute

go-xla/cmd/pjrt_installer:
  - go-xla

go-darwinml:
  - compute

compute-onnx:
  - compute

compute-onnx/cmd/onnxruntime_installer:
  - compute-onnx

gomlx:
  - compute
  - go-xla
  - compute-onnx
  - go-darwinml

go-huggingface:
  - gomlx

onnx-gomlx:
  - gomlx
  - go-huggingface

gomlx/examples:
  - gomlx
  - go-huggingface
  - onnx-gomlx

go-huggingface/modeltests/internal/generators/yzma:
  deps:
    - go-huggingface
  no_tag: true

onnx-gomlx/modeltests/internal/generators/ort:
  deps:
    - go-huggingface
  no_tag: true
```
