# Patch Trial

Use `packetcode trial` from a local Git repository root to compare the
same named Go tests on two committed revisions. A regression test should
fail on the baseline and pass on the candidate. Each guard should pass
on both. The result describes those runs only.

Both commits must already contain the test. For example, commit the
regression test separately before committing the fix. Preview the pair
with a command like this one.

```sh
packetcode trial preview --base HEAD^ --candidate HEAD \
  --test ./internal/app::TestPickerSelectionSurvivesReorder \
  --guard ./internal/app::TestPickerFiltering \
  --fixture internal/app/testdata/catalog.json --expect "lost selection"
```

Review the resolved commit IDs, exact selector, toolchain, timeout,
sandbox and hooks before running. **Only confirm trusted revisions and
hooks.** This runs project code. Temporary checkouts do not isolate
processes, prevent network access by tests or protect host files. Hooks
run under the existing hook policy outside the command sandbox.

Repeat the flags with the returned ID. It covers both commands.
Changing the resolved revisions, inputs, settings, hooks (including enabled packs) or
Go binary requires a new preview.

```sh
packetcode trial run --confirm PREVIEW_ID --base HEAD^ --candidate HEAD \
  --test ./internal/app::TestPickerSelectionSurvivesReorder \
  --guard ./internal/app::TestPickerFiltering \
  --fixture internal/app/testdata/catalog.json --expect "lost selection"
```

## Reading the evidence

- Select one package under the root Go module. Use `.::TestName` for
  the root package. Repeat `--guard` for up to eight distinct top-level
  tests. Without any guards, only the named regression is measured.
- All package `*_test.go` files and every declared `--fixture` must match
  across revisions, including file mode and blob ID. Declare supporting
  data explicitly, up to 64 repository-relative files. External data,
  transitive dependencies, build flags in source and nondeterminism can
  still affect outcomes.
- `--expect` requires a literal substring in the baseline target's raw
  output, before redaction and excerpt limits. Use a non-sensitive phrase.
  Missing, skipped, mismatched or incomplete test events, build errors,
  checkout changes and interrupted runs are inconclusive. Nested cases
  must finish on both sides with the same names. A skipped subtest makes
  the comparison inconclusive even if Go marks its parent as passing.
- Exit zero requires the observed fail-to-pass transition and every
  selected guard passing twice. Other outcomes exit nonzero. Add
  `--json` to the run to capture commit IDs, exits, elapsed nanoseconds,
  named statuses and command artifacts on stdout. Excerpts are filtered,
  stripped of terminal controls and limited to 4,096 characters. Review
  output before sharing. Unknown secrets may survive filtering.

## Execution limits

Preview reads local objects without running the project. After confirmation
the runner writes detached copies from canonical Git blobs. It ignores
the working tree, disables Git lazy fetches and never invokes checkout
hooks or filters. Each side is limited to 16,384 regular files and 64 MiB.
Symlinks, submodules and nested Go modules in the selected path are
unsupported. Tests depending on a `.git` directory may be inconclusive.

Both sides use the same exact `go test -json -count=1 -run` selector.
The runner applies command permission rules and pre-tool hooks, wraps the
command in the configured sandbox when requested, and never retries it
outside the sandbox. Unsandboxed tests receive a temporary home, private
build cache, local module cache and restricted environment. Go module
downloads, workspace mode and toolchain switching are disabled. A Linux
sandbox requires Go visible under `/usr/bin` and dependencies available
inside the sandbox.

Each side defaults to 90 seconds including checkout and hooks. Set
`--timeout` to 1–300 seconds. The runner tracks process groups, handles
interrupts and removes its temporary trees. Exceeding 8 MiB of structured
output or 128 KiB of stderr invalidates that run. The runner checks for
tree changes around execution. These checks cannot detect a change
reverted inside a test or prove that a test reports honestly.
