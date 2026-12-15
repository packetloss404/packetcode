#!/usr/bin/env bash
# Opt-in stress check. Run with TMPDIR on a disk-backed filesystem.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $# -gt 1 || (${1:-} != "" && ${1:-} != --cpu-load) ]]; then
    echo "usage: bash scripts/test-lifecycle-load.sh [--cpu-load]" >&2
    exit 2
fi

mkdir -p dist
tmp=$(mktemp -d dist/lifecycle.XXXXXXXX)
workers=()
cleanup() {
    for pid in "${workers[@]}"; do
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    done
    rm -f "$tmp/overlay.json" "$tmp/atomicfile.go"
    rmdir "$tmp"
}
trap cleanup EXIT

# Go substitutes this file only in the test build. Keep the real Sync,
# rename and directory flush, and refuse to run if the insertion point moves.
source_file=internal/atomicfile/atomicfile.go
awk '
    /if err := tmp\.Sync\(\); err != nil {/ {
        print "    time.Sleep(850 * time.Millisecond)"
        count++
    }
    { print }
    END { if (count != 1) exit 1 }
' "$source_file" > "$tmp/atomicfile.go" || {
    echo "Expected a single temp-file Sync in $source_file" >&2
    exit 1
}
printf '{"Replace":{"%s":"%s/atomicfile.go"}}\n' "$source_file" "$tmp" > "$tmp/overlay.json"

if [[ ${1:-} == --cpu-load ]]; then
    for _ in 1 2; do
        yes >/dev/null &
        workers+=("$!")
    done
fi
printf 'TMPDIR=%s, delay per file sync=850ms, CPU workers=%s\n' "${TMPDIR:-/tmp}" "${#workers[@]}"
go test -race -count=1 -timeout=420s -v -overlay="$tmp/overlay.json" \
    -run '^Test(WaitForJob_(HappyPath|Timeout)|Manager_ReadOnlyJobWithoutVerifyRootCannotSeeWorktree|Engine_(ParentCancellationCancelsAllSpawnedChildren|Cancel|RetryCapIsHard|JoinTimeoutCancelsAndDrainsChildren))$' \
    ./internal/jobs ./internal/workflow
