#!/bin/bash
# Exercise the saved-run shell path with captured and synthetic engine logs.
set -euo pipefail

repo=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
fixtures="$repo/tests/scripts/testdata"
tmp=$(mktemp -d /tmp/tiller-report-check.XXXXXX)
trap 'rm -rf "$tmp"' EXIT
work="$tmp/repo"
fixture_dir="$tmp/fixtures"
mkdir -p "$fixture_dir"
cp "$fixtures"/*.jsonl "$fixtures"/*.events "$fixtures"/*.log "$fixture_dir/"
mkdir -p "$work/tests/scripts" "$work/tests/fixturectl" "$work/tests/logs"
cp "$repo/tests/run.sh" "$work/tests/run.sh"
cp "$repo/tests/scripts/test-report.py" \
    "$repo/tests/scripts/prune-test-logs.sh" "$repo/tests/scripts/prune-test-runs.sh" \
    "$work/tests/scripts/"
cp "$repo/go.mod" "$work/go.mod"
cp "$repo/tests/fixturectl/test_helpers_test.go" "$work/tests/fixturectl/"
cat > "$work/tests/fixturectl/zz_report_probe_test.go" <<'GO'
package main

import "testing"

func TestTillerReportProbeAssertion(t *testing.T) {}
func TestTillerReportProbeAbort(t *testing.T) {}
GO

# Change only the engine invocation in this throwaway copy of the runner.
python3 - "$work/tests/run.sh" <<'PY'
from pathlib import Path
import sys

path = Path(sys.argv[1])
script = path.read_text()
start = script.index('    case "$t" in', script.index('run_one_tier()'))
end = script.index('    tier_end=', start)
fixture_step = '''    if [ "$t" = unit ]; then
        cp "$TILLER_TEST_FIXTURE_DIR/$TILLER_TEST_FIXTURE.jsonl" "$RUN_DIR/$t/out.log"
    else
        cp "$TILLER_TEST_FIXTURE_DIR/$TILLER_TEST_FIXTURE.$t.log" "$RUN_DIR/$t/out.log"
    fi
    if [ "$t" = browser ] || [ "$t" = compat ]; then
        cp "$TILLER_TEST_FIXTURE_DIR/$TILLER_TEST_FIXTURE.$t.events" "$RUN_DIR/$t/fixture.events"
    fi
    rc="${TILLER_TEST_FIXTURE_RC:-0}"
'''
path.write_text(script[:start] + fixture_step + script[end:])
PY

make_load_failure() {
    cat > "$fixture_dir/go-load-failure.jsonl" <<'JSON'
{"Action":"output","Package":"github.com/tiller-router/tiller-router/tests/fixturectl/broken","Output":"broken_test.go:16: expected declaration\n"}
{"Action":"fail","Package":"github.com/tiller-router/tiller-router/tests/fixturectl/broken","Elapsed":0.001}
JSON
}
make_load_failure
trap 'rm -rf "$tmp"' EXIT

run_case() {
    local fixture=$1 tier=$2 rc=$3 expected=$4
    shift 4
    local actual=0 latest
    TILLER_TEST_FIXTURE_DIR="$fixture_dir" TILLER_TEST_FIXTURE="$fixture" \
        TILLER_TEST_FIXTURE_RC="$rc" bash "$work/tests/run.sh" "$@" \
        > "$tmp/stdout" || actual=$?
    [[ "$actual" == "$expected" ]] || {
        echo "$fixture: exit $actual, expected $expected" >&2
        cat "$tmp/stdout" >&2
        return 1
    }
    latest=$(readlink -f "$work/tests/logs/latest")
    for file in summary.txt failures.txt timings.txt tests.txt meta.txt raw.log full.log; do
        [[ -f "$latest/$file" ]] || { echo "$fixture: missing $file" >&2; return 1; }
    done
    cmp -s "$tmp/stdout" "$latest/summary.txt" || {
        echo "$fixture: stdout differs from summary.txt" >&2
        return 1
    }
    [[ -d "$latest/detail/$tier" ]] || { echo "$fixture: missing detail folder" >&2; return 1; }
    [[ -f "$work/tests/logs/history.tsv" ]] || { echo "$fixture: missing history.tsv" >&2; return 1; }
}

run_case go-clean unit 0 0 --exact tests/fixturectl/TestReportHelpers
latest=$(readlink -f "$work/tests/logs/latest")
grep -F 'pass=1 fail=0 error=0' "$latest/summary.txt" >/dev/null
grep -F 'NOTE	test_helpers_test.go:18: report helpers are available' "$latest/detail/unit"/*.log >/dev/null
grep -F 'PASS	tests/fixturectl/TestReportHelpers' "$latest/tests.txt" >/dev/null

run_case go-assertion unit 1 1 --unit -run '^TestTillerReportProbeAssertion$'
latest=$(readlink -f "$work/tests/logs/latest")
grep -F 'FAIL tests/fixturectl/TestTillerReportProbeAssertion zz_report_probe_test.go:11: expected 3, got 2' "$latest/failures.txt" >/dev/null
grep -F 'ASSERT	zz_report_probe_test.go:11: expected 3, got 2' "$latest/detail/unit"/*.log >/dev/null

run_case go-death unit 1 1 --exact tests/fixturectl/TestTillerReportProbeAbort
latest=$(readlink -f "$work/tests/logs/latest")
grep -F 'ERROR tests/fixturectl/TestTillerReportProbeAbort' "$latest/failures.txt" >/dev/null
grep -F 'zz_report_probe_test.go:16' "$latest/failures.txt" >/dev/null
grep -F 'COUNT MISMATCH' "$latest/failures.txt" >/dev/null

run_case go-load-failure unit 1 1 --unit
latest=$(readlink -f "$work/tests/logs/latest")
grep -F 'TEST CRASH tests/fixturectl/broken/[package] broken_test.go:16:' "$latest/failures.txt" >/dev/null

run_case browser-count-mismatch browser 0 1 --browser
latest=$(readlink -f "$work/tests/logs/latest")
grep -F 'COUNT MISMATCH: counts unreliable' "$latest/summary.txt" >/dev/null

run_case browser-death browser 124 1 --browser
latest=$(readlink -f "$work/tests/logs/latest")
grep -F 'ERROR tests/browser/probe.spec.js :: interrupted probe' "$latest/failures.txt" >/dev/null
grep -F 'probe.spec.js:42' "$latest/failures.txt" >/dev/null

bash "$work/tests/run.sh" --last > "$tmp/last"
cmp -s "$tmp/last" "$latest/summary.txt"
bash "$work/tests/run.sh" --full 'tests/browser/probe.spec.js :: interrupted probe' > "$tmp/full"
grep -F 'probe.spec.js:42' "$tmp/full" >/dev/null
if grep -F 'helper.js:99' "$tmp/full" >/dev/null; then
    echo "failure detail attributed a frame from a different source file" >&2
    exit 1
fi
run_case compat-success compat 0 0 --compat
latest=$(readlink -f "$work/tests/logs/latest")
grep -F 'PASS	tests/compatibility/SDK probe' "$latest/tests.txt" >/dev/null
grep -F 'PASS	tests/compatibility/Hermes probe' "$latest/tests.txt" >/dev/null
bash "$work/tests/run.sh" --prune --keep 2 >/dev/null
[[ $(find "$work/tests/logs/runs" -mindepth 1 -maxdepth 1 -type d | wc -l) -eq 2 ]]

echo "test-report selftest passed"
