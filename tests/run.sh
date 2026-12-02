#!/bin/bash
# tests/run.sh — unified test runner for tiller-router.
#
# Runs the selected test tiers, writes ALL detail to
# tests/logs/runs/<UTC-ts>-<tiers>/, and prints only a one-line-per-tier
# summary to stdout with a pointer to that folder. The full output is
# ALWAYS on disk — never re-run just to see more.
#
# Usage:
#   ./tests/run.sh                      # default preset: unit + vet + runtime
#   ./tests/run.sh --unit --vet         # pick specific tiers
#   ./tests/run.sh --all                # every tier
#   ./tests/run.sh --last               # print the newest run's summary + paths (no run)
#   ./tests/run.sh --unit -run 'TestA|TestB'  # Go's regular-expression filter
#   ./tests/run.sh --exact TestName     # run one exact Go test/subtest
#   ./tests/run.sh --full TEST          # print a saved per-test log
#   ./tests/run.sh --prune [--keep N]   # prune old runs (default: keep all, no-op)
#   ./tests/run.sh --list               # list tiers and exit
#
# Env overrides:
#   TILLER_TEST_JOBS   tier lanes. Default 1 (serial). >1 runs the browser tier
#                      in a parallel lane while the remaining tiers run serially
#                      in the foreground; see the note by JOBS below for why the
#                      overlap is off by default.
#
# Tiers:
#   unit     Go unit/integration tests (./tiller-go.sh test)
#   vet      Go static analysis (./tiller-go.sh vet)
#   browser  Playwright admin UI tests (tests/browser/run.sh)
#   compat   Real SDK/CLI compatibility probes (tests/compatibility/run.sh)
#   runtime  Read-only rootfs / caps / backup checks (tests/runtime-readonly.sh)
#
# Output levels (all written to the run folder every time):
#   L1  summary.txt   per-tier pass/fail + elapsed + first error + folder path
#   L2  timings.txt   per-tier elapsed + per-test breakdown + browser phases
#   L3  full.log      concat of every tier's complete output (tier-tagged)
#   meta.txt          run id, tiers, git SHA/branch/dirty, toolchain image
#       <tier>/out.log  each tier's raw output
#
# Retention: runs are kept in full (no automatic pruning) so an agent can
# always dig into an earlier run. Reclaim space explicitly with:
#   ./tests/run.sh --prune --keep 20
# tests/logs/history.tsv is an append-only ledger that survives pruning.
#
# The stdout block is L1 only — context-cheap for agents. Detail lives in
# the folder; the summary's `detail:` line points straight at it.

set -eu

REPO_ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
cd "$REPO_ROOT"

RUNS_DIR="tests/logs/runs"
LATEST_LINK="tests/logs/latest"
HISTORY="tests/logs/history.tsv"

# --- mode flags -----------------------------------------------------------
SHOW_LAST=0
DO_PRUNE=0
PRUNE_KEEP=""
FULL_TEST=""
GO_FILTER=""
EXACT_TEST=""

# --- tier selection -------------------------------------------------------
declare -A TIER_SELECTED=()
ALL_TIERS=(unit vet browser compat runtime)

args=("$@")
i=0
while [ "$i" -lt "${#args[@]}" ]; do
    arg="${args[$i]}"
    case "$arg" in
        --unit)     TIER_SELECTED[unit]=1 ;;
        --vet)      TIER_SELECTED[vet]=1 ;;
        --browser)  TIER_SELECTED[browser]=1 ;;
        --compat)   TIER_SELECTED[compat]=1 ;;
        --runtime)  TIER_SELECTED[runtime]=1 ;;
        --all)      for t in "${ALL_TIERS[@]}"; do TIER_SELECTED[$t]=1; done ;;
        --last)     SHOW_LAST=1 ;;
        --full)
            i=$((i + 1))
            [ "$i" -lt "${#args[@]}" ] || { echo "tests/run.sh: --full requires a test identity" >&2; exit 2; }
            FULL_TEST="${args[$i]}"
            ;;
        -run)
            i=$((i + 1))
            [ "$i" -lt "${#args[@]}" ] || { echo "tests/run.sh: -run requires a regular expression" >&2; exit 2; }
            GO_FILTER="${args[$i]}"
            ;;
        -run=*) GO_FILTER="${arg#-run=}" ;;
        --exact)
            i=$((i + 1))
            [ "$i" -lt "${#args[@]}" ] || { echo "tests/run.sh: --exact requires a test name" >&2; exit 2; }
            EXACT_TEST="${args[$i]}"
            ;;
        --prune)    DO_PRUNE=1 ;;
        --keep)
            i=$((i + 1))
            if [ "$i" -ge "${#args[@]}" ]; then
                echo "tests/run.sh: --keep requires a number" >&2
                exit 2
            fi
            PRUNE_KEEP="${args[$i]}"
            ;;
        --list)
            echo "Tiers: ${ALL_TIERS[*]}"
            echo "Flags:  --unit --vet --browser --compat --runtime --all"
            echo "Modes:  --last | --prune [--keep N] | --list"
            exit 0
            ;;
        -h|--help)
            sed -n '2,/^$/p' "$0" | sed 's/^# \{0,1\}//'
            exit 0
            ;;
        *)
            echo "tests/run.sh: unknown flag '$arg' (try --help)" >&2
            exit 2
            ;;
    esac
    i=$((i + 1))
done

# --- --last: print the newest run, no execution ---------------------------
newest_run() {
    if [ -L "$LATEST_LINK" ]; then
        readlink -f "$LATEST_LINK"
        return
    fi
    ls -1dt "$RUNS_DIR"/*/ 2>/dev/null | head -1 | sed 's:/$::'
}

if [ "$SHOW_LAST" -eq 1 ]; then
    latest=$(newest_run)
    if [ -z "${latest:-}" ]; then
        echo "tests/run.sh: no runs yet under $RUNS_DIR/" >&2
        exit 1
    fi
    cat "$latest/summary.txt" 2>/dev/null || echo "(no summary.txt)"
    exit 0
fi

if [ -n "$FULL_TEST" ]; then
    latest=$(newest_run)
    [ -n "${latest:-}" ] || { echo "tests/run.sh: no runs yet under $RUNS_DIR/" >&2; exit 1; }
    python3 tests/scripts/test-report.py full "$latest" "$FULL_TEST"
    exit $?
fi

# --- --prune: optional, explicit LRU pruning ------------------------------
if [ "$DO_PRUNE" -eq 1 ]; then
    if [ -z "$PRUNE_KEEP" ]; then
        echo "tests/run.sh: --prune requires --keep N (runs are kept in full by default)" >&2
        exit 2
    fi
    KEEP_BROWSER="$PRUNE_KEEP" KEEP_COMPAT="$PRUNE_KEEP" KEEP_GO="$PRUNE_KEEP" \
        . tests/scripts/prune-test-logs.sh
    bash tests/scripts/prune-test-runs.sh "$PRUNE_KEEP"
    echo "pruned $RUNS_DIR/ to the newest $PRUNE_KEEP runs" >&2
    exit 0
fi

if [ -n "$GO_FILTER" ] && [ -n "$EXACT_TEST" ]; then
    echo "tests/run.sh: choose either -run or --exact" >&2
    exit 2
fi
GO_PACKAGE="./..."
if [ -n "$EXACT_TEST" ]; then
    # Accept either a bare Go test name or its package-qualified tests.txt ID.
    if [[ "$EXACT_TEST" =~ ^(.+)/((Test|Example)[^/]*(/.*)?)$ ]]; then
        GO_PACKAGE="./${BASH_REMATCH[1]}"
        EXACT_TEST="${BASH_REMATCH[2]}"
    fi
    GO_FILTER=$(python3 -c 'import re,sys; meta="\\\\.^$|?*+()[]{}"; print("/".join("^"+"".join("\\\\"+c if c in meta else c for c in part)+"$" for part in sys.argv[1].split("/")))' "$EXACT_TEST")
fi
GO_ARGS=()
if [ -n "$GO_FILTER" ]; then
    [ -n "${TIER_SELECTED[unit]:-}" ] || {
        [ "${#TIER_SELECTED[@]}" -eq 0 ] || { echo "tests/run.sh: -run and --exact require --unit" >&2; exit 2; }
        TIER_SELECTED[unit]=1
    }
    GO_ARGS+=("-run=$GO_FILTER")
fi

# default preset: fast, high-signal. Use --all for everything.
if [ "${#TIER_SELECTED[@]}" -eq 0 ]; then
    TIER_SELECTED[unit]=1
    TIER_SELECTED[vet]=1
    TIER_SELECTED[runtime]=1
fi

SELECTED=()
for t in "${ALL_TIERS[@]}"; do
    [ -n "${TIER_SELECTED[$t]:-}" ] && SELECTED+=("$t")
done

# --- run id + folder ------------------------------------------------------
TS=$(date -u +%Y%m%dT%H%M%S)-$$
TIER_LABEL=$(IFS=,; echo "${SELECTED[*]}")
RUN_DIR="tests/logs/runs/${TS}-${TIER_LABEL}"

mkdir -p "$RUN_DIR"
exec 9>"$RUN_DIR/.lock"
flock 9
for t in "${SELECTED[@]}"; do
    mkdir -p "$RUN_DIR/$t"
done

# --- tier lanes ------------------------------------------------------------
# TILLER_TEST_JOBS>1 runs the browser tier in a parallel lane while the other
# tiers run serially in the foreground. OFF by default (1): measured on a
# 6-core/23 GiB box it cut wall-clock 112s -> 71s when the box was otherwise
# idle, but when an image rebuild ran alongside it the host was starved and a
# timing-sensitive unit test failed (TestSessionCacheSlidingRenewal,
# cache_test.go:213 "session sliding renewal failed: verifies = 2, want 1").
# Every source change forces a router-image rebuild, so that contention is the
# common case, not a corner case. Enable deliberately on a large, quiet
# machine: TILLER_TEST_JOBS=2.
JOBS="${TILLER_TEST_JOBS:-1}"
case "$JOBS" in ''|*[!0-9]*|0) JOBS=1 ;; esac
TIMEOUT_SECONDS="${TILLER_TEST_TIMEOUT:-600}"
case "$TIMEOUT_SECONDS" in ''|*[!0-9]*|0) echo "TILLER_TEST_TIMEOUT must be a positive number of seconds" >&2; exit 2 ;; esac

# --- run metadata ---------------------------------------------------------
git_sha="unknown"
git_branch="unknown"
git_dirty="unknown"
if git rev-parse --git-dir >/dev/null 2>&1; then
    git_sha=$(git rev-parse HEAD 2>/dev/null || echo unknown)
    git_branch=$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)
    if [ -n "$(git status --porcelain 2>/dev/null)" ]; then
        git_dirty="dirty"
    else
        git_dirty="clean"
    fi
fi
# Single source of truth for the Go image is ./tiller-go.sh.
image=$(grep -m1 '^GO_IMAGE=' tiller-go.sh 2>/dev/null | cut -d'"' -f2 || echo unknown)
go_version=$(docker run --rm --entrypoint go "$image" version 2>/dev/null || echo unavailable)
docker_version=$(docker version --format '{{.Server.Version}}' 2>/dev/null || echo unavailable)
cpu_count=$(nproc 2>/dev/null || echo unknown)
ram_kib=$(awk '/^MemTotal:/ {print $2}' /proc/meminfo 2>/dev/null || echo unknown)
disk_info=$(df -Pk . | awk 'NR == 2 {print "total_kib=" $2 ",available_kib=" $4}')
node_version=$(node --version 2>/dev/null || echo unavailable)
python_version=$(python3 --version 2>&1 || echo unavailable)

{
    echo "run_id:    ${TS}-${TIER_LABEL}"
    echo "started:   $(date -u +%Y-%m-%dT%H:%M:%SZ)"
    echo "host:      $(hostname 2>/dev/null || echo unknown)"
    echo "tiers:     ${TIER_LABEL}"
    echo "git_sha:   ${git_sha}"
    echo "git_br:    ${git_branch}"
    echo "git_state: ${git_dirty}"
    echo "image:     ${image}"
    echo "go:        ${go_version}"
    echo "docker:    ${docker_version}"
    echo "cpus:      ${cpu_count}"
    echo "ram_kib:   ${ram_kib}"
    echo "disk:      ${disk_info}"
    echo "node:      ${node_version}"
    echo "python:    ${python_version}"
    echo "timeout_s: ${TIMEOUT_SECONDS}"
    echo "jobs:      ${JOBS}"
    echo "browser_workers: ${TILLER_BROWSER_WORKERS:-auto}"
    echo "go_parallel: ${TILLER_GO_PARALLEL:-auto}"
} > "$RUN_DIR/meta.txt"

# --- run tiers ------------------------------------------------------------
declare -A TIER_RC=()
declare -A TIER_ELAPSED=()

# Run one tier and record its rc + elapsed in TIER_RC / TIER_ELAPSED.
run_one_tier() {
    local t=$1 tier_start tier_end rc=0
    echo "  running $t ..." >&2
    tier_start=$(date +%s.%N)
    case "$t" in
        unit)
            TILLER_TEST_DIR="$RUN_DIR/unit" \
                timeout --signal=TERM --kill-after=20s "${TIMEOUT_SECONDS}s" \
                ./tiller-go.sh test -count=1 -json "${GO_ARGS[@]}" "$GO_PACKAGE" >/dev/null 2>&1 || rc=$?
            ;;
        vet)
            TILLER_TEST_DIR="$RUN_DIR/vet" \
                timeout --signal=TERM --kill-after=20s "${TIMEOUT_SECONDS}s" \
                ./tiller-go.sh vet ./... >/dev/null 2>&1 || rc=$?
            ;;
        browser)
            TILLER_TEST_DIR="$RUN_DIR/browser" TILLER_TEST_PROTOCOL=1 \
                timeout --signal=TERM --kill-after=20s "${TIMEOUT_SECONDS}s" \
                ./tests/browser/run.sh >/dev/null 2>&1 || rc=$?
            ;;
        compat)
            TILLER_TEST_DIR="$RUN_DIR/compat" TILLER_TEST_PROTOCOL=1 \
                timeout --signal=TERM --kill-after=20s "${TIMEOUT_SECONDS}s" \
                ./tests/compatibility/run.sh >/dev/null 2>&1 || rc=$?
            ;;
        runtime)
            TILLER_TEST_DIR="$RUN_DIR/runtime" \
                timeout --signal=TERM --kill-after=20s "${TIMEOUT_SECONDS}s" \
                ./tests/runtime-readonly.sh >/dev/null 2>&1 || rc=$?
            ;;
    esac
    tier_end=$(date +%s.%N)
    TIER_RC[$t]=$rc
    TIER_ELAPSED[$t]=$(awk "BEGIN {printf \"%.1f\", $tier_end - $tier_start}")
    printf '%s %s\n' "$rc" "${TIER_ELAPSED[$t]}" > "$RUN_DIR/$t/result"
    case "$t" in
        unit) python3 tests/scripts/test-report.py go "$RUN_DIR" ;;
        vet|runtime)
            source_name="$t"
            python3 tests/scripts/test-report.py scenario "$RUN_DIR" "$t" "$source_name" "$rc" "${TIER_ELAPSED[$t]}"
            ;;
    esac
}

run_start=$(date +%s.%N)

lane_pid=""
if [ "$JOBS" -gt 1 ] && [ -n "${TIER_SELECTED[browser]:-}" ]; then
    echo "  overlapping: browser runs in a parallel lane (TILLER_TEST_JOBS=$JOBS)" >&2
    (
        run_one_tier browser
        # The lane subshell's own rc/elapsed must travel back to the parent, so
        # it is written out rather than exported (array writes don't survive a
        # subshell).
        echo "${TIER_RC[browser]:-1} ${TIER_ELAPSED[browser]:-0}" > "$RUN_DIR/browser/lane"
    ) &
    lane_pid=$!
fi

for t in "${SELECTED[@]}"; do
    if [ -n "$lane_pid" ] && [ "$t" = "browser" ]; then continue; fi
    run_one_tier "$t"
    # Let any tee'd process substitution flush before we read the file. Only a
    # bare `wait` does that, and it is safe only with no live lane — otherwise it
    # would block until the browser lane finished.
    [ -n "$lane_pid" ] || wait 2>/dev/null || true
done

if [ -n "$lane_pid" ]; then
    wait "$lane_pid" || true
    if [ -s "$RUN_DIR/browser/lane" ]; then
        read -r lane_rc lane_el < "$RUN_DIR/browser/lane"
    else
        lane_rc=1
        lane_el=0
    fi
    rm -f "$RUN_DIR/browser/lane"
    TIER_RC[browser]=$lane_rc
    TIER_ELAPSED[browser]=$lane_el
fi

run_end=$(date +%s.%N)
total_elapsed=$(awk "BEGIN {printf \"%.1f\", $run_end - $run_start}")
echo "$total_elapsed" > "$RUN_DIR/elapsed"
overall_rc=0
python3 tests/scripts/test-report.py render "$RUN_DIR" "${SELECTED[@]}" || overall_rc=$?
overall_str=$(awk '/  overall / {print $2}' "$RUN_DIR/summary.txt")

# --- latest pointer + durable history -------------------------------------
exec 8>tests/logs/.index.lock
flock 8
ln -s "runs/${TS}-${TIER_LABEL}" "tests/logs/.latest-${TS}-$$"
mv -Tf "tests/logs/.latest-${TS}-$$" "$LATEST_LINK"

if [ ! -f "$HISTORY" ]; then
    printf 'timestamp\tsha\tbranch\tstate\ttiers\toverall\telapsed_s\trun_dir\n' > "$HISTORY"
fi
printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
    "$TS" "$git_sha" "$git_branch" "$git_dirty" "$TIER_LABEL" "$overall_str" "$total_elapsed" "$RUN_DIR" \
    >> "$HISTORY"

exit "$overall_rc"
