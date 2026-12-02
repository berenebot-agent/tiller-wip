#!/bin/bash
# tests/browser/run.sh — run the Playwright admin UI browser tests.
#
# Fully containerized (no host Node/Go needed). Builds the router + browser
# images ONCE, then starts the mock upstream and a router from a FRESH temp
# data dir so each run is isolated (no cross-test state leaks from a shared
# live DB). Builds use BuildKit RUN-cache mounts and --pull=false so base
# image + package layers are reused locally instead of re-downloaded every run.
#
# Usage:  ./tests/browser/run.sh
#
# Env overrides:
#   TILLER_BROWSER_WORKERS       admin shards (default: host-sized — see
#                               auto_workers below); one activity lane is added
#   TILLER_BROWSER_BASE_URL  base URL for playwright (default http://127.0.0.1:18080)
#   TILLER_BROWSER_MOCK_BASE_URL  mock upstream /v1 base (default http://127.0.0.1:18081/v1)
#   TILLER_BROWSER_REBUILD=1  force-rebuild the browser + fixturectl images
#   TILLER_BROWSER_SPECS     space-separated specs for a targeted run (one shard,
#                           no additional Activity or first-run suite)
#                               (set after changing the browser Dockerfile, package
#                               deps, copied JS, fixturectl code, or router code if
#                               reusing a previously built router image).

set -eu

repo_dir=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
password=browser-test-password

# Shard count is host-sized rather than hardcoded. Measured on a 6-core/23 GiB
# box (warm images, one sample each): 3 shards 85s, 4 shards 71s, 5 shards 74s —
# so more shards stop helping once the box is oversubscribed (each shard runs a
# whole Chromium plus its own router). Formula: min(4, cores-1) floored at 2,
# and 2 on hosts under 8 GiB where the extra containers do not fit. Override
# with TILLER_BROWSER_WORKERS / PLAYWRIGHT_WORKERS.
auto_workers() {
    local cores mem_gb
    cores=$(nproc 2>/dev/null || echo 2)
    case "$cores" in ''|*[!0-9]*) cores=2 ;; esac
    mem_gb=$(( $(awk '/^MemTotal:/ {print $2}' /proc/meminfo 2>/dev/null || echo 0) / 1024 / 1024 ))
    if [ "$mem_gb" -lt 8 ]; then echo 2; return; fi
    local w=$((cores - 1))
    [ "$w" -gt 4 ] && w=4
    [ "$w" -lt 2 ] && w=2
    echo "$w"
}

workers=${TILLER_BROWSER_WORKERS:-${PLAYWRIGHT_WORKERS:-$(auto_workers)}}
specs=(admin.spec.js virtual-targets.spec.js live.spec.js capabilities.spec.js oauth-redirect.spec.js analytics.spec.js provider-usage.spec.js provider-history.spec.js google-link.spec.js passkey.spec.js api-tokens.spec.js templates.spec.js turnstile-gate.spec.js telemetry.spec.js)
if [ -n "${TILLER_BROWSER_SPECS:-}" ]; then
    read -r -a specs <<< "$TILLER_BROWSER_SPECS"
    workers=1
fi
run_id=tiller-browser-$$
ports_file=$(mktemp)
run_start=$(date +%s)
note_phase() {
    echo "==> $1"
}
# Phase timing: record epoch seconds at each phase boundary so the final
# summary can report explicit durations. phase_start is the run start; each
# phase_name/_epoch marks the beginning of a phase.
phase_start=$(date +%s)
phase_name=""
phase_epoch=$phase_start
phase_timing() {
    # Announce the end of the previous phase and the start of the next.
    # The `t+Ns` stamp on the start line is the run-relative offset, so a phase's
    # span is unambiguous even when the interleaved stdout/stderr lines arrive
    # out of order in the captured log.
    local now; now=$(date +%s)
    if [ -n "$phase_name" ]; then
        local elapsed=$((now - phase_epoch))
        echo "    phase: $phase_name — ${elapsed}s"
    fi
    phase_name="$1"
    phase_epoch=$now
    echo "==> $1 (t+$((now - phase_start))s)"
}
# Per-run scratch lives under tests/logs/ (gitignored). Holds the activity
# router's host-mounted data dir, the extracted fixturectl binary, the run
# log, and the Playwright artifacts (preserved on failure, auto-removed on
# success). The old /tmp mktemp path had external-permission issues.
# Prune stale runs first so interrupted runs don't accumulate on disk.
. "$repo_dir/tests/scripts/prune-test-logs.sh"
. "$repo_dir/tests/scripts/prune-test-images.sh"
mkdir -p tests/logs
# When wrapped by tests/run.sh, TILLER_TEST_DIR points at the tier's folder
# inside the unified run dir — use it directly and let the wrapper own
# lifecycle + pruning. When unset, use the dated per-run dir as before.
if [ -n "${TILLER_TEST_DIR:-}" ]; then
    run_dir=$(cd "$TILLER_TEST_DIR" 2>/dev/null && pwd || echo "$TILLER_TEST_DIR")
    WRAPPED=1
else
    run_dir="$(pwd)/tests/logs/$run_id"
    WRAPPED=0
fi
mkdir -p "$run_dir/playwright-results" "$run_dir/activity-data"
# Capture the full run output to a per-run log file. The summary block at the
# end prints this path; on failure the first error is also inlined. Every
# line of the run is prefixed with the elapsed time since the run started
# (via tests/scripts/ts-filter.py) so a single log scan tells you exactly
# when each step happened.
RUN_LOG="$run_dir/$(if [ "${WRAPPED:-0}" -eq 1 ]; then echo out.log; else echo run.log; fi)"
exec > >(python3 -u tests/scripts/ts-filter.py | tee "$RUN_LOG") 2>&1

case "$workers" in
    ''|*[!0-9]*|0) echo "TILLER_BROWSER_WORKERS must be a positive integer" >&2; exit 2 ;;
esac

probe_port() {
    python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()'
}

stop_containers() {
    containers=$(docker ps -aq --filter "name=$run_id-router-" --filter "name=$run_id-mock-" --filter "name=$run_id-playwright-")
    if [ -n "$containers" ]; then docker rm -f $containers >/dev/null 2>&1 || true; fi
}

cleanup() {
    stop_containers
    # Bound the content-tagged test images once our containers are gone; see
    # prune-test-images.sh (a dev-<hash> tag per source edit, ~3.7GB each).
    run_prune_test_images || true
    [ -z "${pids_file:-}" ] || rm -f "$pids_file"
    # wrapper (tests/run.sh) manages the run dir lifecycle + pruning
    [ "${WRAPPED:-0}" -eq 1 ] && return 0
    rm -f "$ports_file"
    if [ -n "${run_dir:-}" ] && [ -d "$run_dir" ]; then
        # Preserve the run on failure (artifacts are still in $run_dir for
        # inspection); clean up on success. The activity router chowns its
        # data dir to uid 65532, so a plain rm may fail; fall back to a root
        # throwaway container to remove the tree.
        if [ "${playwright_status:-0}" -eq 0 ]; then
            if ! rm -rf "$run_dir" 2>/dev/null; then
                # The activity router chowns its data dir to uid 65532, so a
                # plain rm fails. Remove the tree's contents as root (the
                # mount root itself can't be removed from inside the
                # container), then let the host rm the now-empty dir.
                docker run --rm -v "$run_dir:/cleanup:rw" python:3.13-alpine python -c "import shutil,os; [shutil.rmtree(os.path.join('/cleanup',d)) if os.path.isdir(os.path.join('/cleanup',d)) else os.remove(os.path.join('/cleanup',d)) for d in os.listdir('/cleanup')]" >/dev/null 2>&1 || true
                rm -rf "$run_dir" 2>/dev/null || true
            fi
        else
            echo "==> preserving failed-run artifacts at $run_dir" >&2
        fi
    fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
stop_containers

# BuildKit is required for the RUN cache mounts in the test Dockerfiles.
export DOCKER_BUILDKIT=1

. "$repo_dir/tests/scripts/build-router.sh"
. "$repo_dir/tests/scripts/image-hashes.sh"

# Reclaim images from earlier source revisions before building: each run tags
# its images with a content hash, so an edit-and-test loop would otherwise
# add a fresh 3.7GB browser image per run with no upper bound.
PRUNE_KEEP="$BROWSER_IMAGE $FIXTURE_IMAGE $ROUTER_IMAGE"
run_prune_test_images

# Build the browser + fixturectl images with content-derived tags so a code
# change always triggers a rebuild and an unchanged codebase always reuses the
# prepared image. Set TILLER_BROWSER_REBUILD=1 to force a rebuild regardless.
if [ "${TILLER_BROWSER_REBUILD:-0}" = "1" ] || ! docker image inspect "$BROWSER_IMAGE" >/dev/null 2>&1; then
    echo "==> Building $BROWSER_IMAGE"
    docker build --pull=false -t "$BROWSER_IMAGE" "$repo_dir/tests/browser"
else
    echo "==> $BROWSER_IMAGE (cached, skip build; set TILLER_BROWSER_REBUILD=1 to force)"
fi

if [ "${TILLER_BROWSER_REBUILD:-0}" = "1" ] || ! docker image inspect "$FIXTURE_IMAGE" >/dev/null 2>&1; then
    echo "==> Building $FIXTURE_IMAGE"
    docker build --pull=false -q -t "$FIXTURE_IMAGE" -f "$repo_dir/tests/fixturectl/Dockerfile" "$repo_dir" >/dev/null
else
    echo "==> $FIXTURE_IMAGE (cached, skip build)"
fi
fixture_cid=$(docker create "$FIXTURE_IMAGE" /fixturectl)
docker cp "$fixture_cid:/fixturectl" "$run_dir/fixturectl"
docker rm "$fixture_cid" >/dev/null
chmod +x "$run_dir/fixturectl"
phase_timing "images built and fixturectl extracted"

echo "==> Starting $workers isolated mock/router pairs"
for i in $(seq 0 $((workers - 1))); do
    if [ "$workers" = 1 ] && [ -n "${TILLER_BROWSER_MOCK_PORT:-}" ]; then mock_port=$TILLER_BROWSER_MOCK_PORT; else mock_port=$(probe_port); fi
    if [ "$workers" = 1 ] && [ -n "${TILLER_BROWSER_ROUTER_PORT:-}" ]; then router_port=$TILLER_BROWSER_ROUTER_PORT; else router_port=$(probe_port); fi
    mock_name="$run_id-mock-$i"
    router_name="$run_id-router-$i"
    mkdir -p "$run_dir/worker-$i-data"
    echo "$i $router_port $mock_port" >> "$ports_file"
    docker run --rm -d --name "$mock_name" --network host \
        -v "$repo_dir/tests/compatibility/mock_upstream.py:/mock_upstream.py:ro" \
        -e TILLER_MOCK_PORT="$mock_port" \
        python:3.13-alpine python /mock_upstream.py >/dev/null
    # The worker router's /data is a per-shard host mount so fixturectl (invoked
    # by seedClient in the normal specs, against the same mount inside the
    # browser container) can insert deterministic client fixtures without the
    # costly Argon2 create flow. Started as root so the router's own privdrop
    # chowns the fresh mount to its runtime user, exactly like the documented
    # compose posture and the activity lane.
    docker run --rm -d --name "$router_name" --network host \
        --user 0:0 \
        -v "$run_dir/worker-$i-data:/data" \
        -e TILLER_LISTEN_ADDR="127.0.0.1:$router_port" \
        -e TILLER_USERNAME=admin \
        -e TILLER_PASSWORD="$password" \
        -e TILLER_LOG_LEVEL=warn \
    -e DO_NOT_TRACK=1 \
        -e DO_NOT_TRACK=1 \
        -e TILLER_CONSOLE_REQUESTS_PER_MINUTE=100000 \
        "$ROUTER_IMAGE" >/dev/null
done

activity_mock_port=$(probe_port)
activity_router_port=$(probe_port)
docker run --rm -d --name "$run_id-mock-activity" --network host \
    -v "$repo_dir/tests/compatibility/mock_upstream.py:/mock_upstream.py:ro" \
    -e TILLER_MOCK_PORT="$activity_mock_port" \
    python:3.13-alpine python /mock_upstream.py >/dev/null
# The activity router's /data is a host mount so fixturectl (invoked by the
# activity spec, against the same mount inside the browser container) can seed
# rows directly. Started as root so the router's own privdrop chowns the fresh
# mount to its runtime user, exactly like the documented compose posture.
docker run --rm -d --name "$run_id-router-activity" --network host \
    --user 0:0 \
    -v "$run_dir/activity-data:/data" \
    -e TILLER_LISTEN_ADDR="127.0.0.1:$activity_router_port" \
    -e TILLER_USERNAME=admin \
    -e TILLER_PASSWORD="$password" \
    -e TILLER_LOG_LEVEL=warn \
    -e DO_NOT_TRACK=1 \
    -e TILLER_CONSOLE_REQUESTS_PER_MINUTE=100000 \
    "$ROUTER_IMAGE" >/dev/null

# First-run lane: a router started with NO admin credentials, exactly like a
# fresh `docker compose up`. The first-run spec claims it through the setup
# page, then exercises the onboarding wizard end to end.
firstrun_mock_port=$(probe_port)
firstrun_router_port=$(probe_port)
docker run --rm -d --name "$run_id-mock-firstrun" --network host \
    -v "$repo_dir/tests/compatibility/mock_upstream.py:/mock_upstream.py:ro" \
    -e TILLER_MOCK_PORT="$firstrun_mock_port" \
    python:3.13-alpine python /mock_upstream.py >/dev/null
docker run --rm -d --name "$run_id-router-firstrun" --network host \
    --user 0:0 \
    -v "$run_dir/firstrun-data:/data" \
    -e TILLER_LISTEN_ADDR="127.0.0.1:$firstrun_router_port" \
    -e TILLER_LOG_LEVEL=warn \
    -e DO_NOT_TRACK=1 \
    "$ROUTER_IMAGE" >/dev/null
phase_timing "containers started"

# Every router runs with DO_NOT_TRACK=1: no browser test may send automatic
# telemetry to the production QuollCall collector. Feedback submissions are
# mocked in the browser (telemetry.spec.js) for the same reason.

# Wait for every mock/router to become ready CONCURRENTLY. All containers were
# started above, so polling them one at a time only serializes a wait that can
# run in parallel. wait_url polls a URL every 0.25s and records
# `status name elapsed_s attempts` to a result file (elapsed and attempts are
# printed as a per-endpoint report below — without them a slow phase cannot be
# attributed to the dependency that was slow).
wait_url() {
    name=$1 url=$2 limit=$3 out=$4
    tries=0
    start=$(date +%s.%N)
    status=FAIL
    while [ "$tries" -lt "$((limit * 4))" ]; do
        if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
            status=OK
            break
        fi
        tries=$((tries + 1))
        sleep 0.25
    done
    elapsed=$(awk "BEGIN {printf \"%.2f\", $(date +%s.%N) - $start}")
    echo "$status $name $elapsed $tries" > "$out"
    [ "$status" = OK ]
}

ready_dir=$(mktemp -d)
ready_pids=""
probe_endpoint() {
    name=$1 url=$2 limit=$3
    wait_url "$name" "$url" "$limit" "$ready_dir/$name" &
    ready_pids="$ready_pids $!"
}
echo "==> Waiting for mock/router readiness (all endpoints in parallel)"
while read -r i router_port mock_port; do
    probe_endpoint "worker$i-mock" "http://127.0.0.1:$mock_port/v1/models" 60
    probe_endpoint "worker$i-router" "http://127.0.0.1:$router_port/health/ready" 40
done < "$ports_file"
probe_endpoint "activity-mock" "http://127.0.0.1:$activity_mock_port/v1/models" 60
probe_endpoint "activity-router" "http://127.0.0.1:$activity_router_port/health/ready" 40
probe_endpoint "firstrun-mock" "http://127.0.0.1:$firstrun_mock_port/v1/models" 60
probe_endpoint "firstrun-router" "http://127.0.0.1:$firstrun_router_port/health/ready" 40
for p in $ready_pids; do
    wait "$p" || true
done
failed=""
echo "==> Readiness per endpoint (slowest first):"
for f in "$ready_dir"/*; do
    [ -f "$f" ] || continue
    read -r status name elapsed attempts < "$f"
    printf '%s %s %s %s\n' "$elapsed" "$name" "$status" "$attempts"
done | sort -rn | awk '{printf "    %7.2fs  %-24s %-4s  %s polls\n", $1, $2, $3, $4}'
for f in "$ready_dir"/*; do
    [ -f "$f" ] || continue
    read -r status name elapsed attempts < "$f"
    if [ "$status" != "OK" ]; then
        failed="$failed $name"
    fi
done
rm -rf "$ready_dir"
if [ -n "$failed" ]; then
    echo "FAIL: never became ready:$failed" >&2
    exit 1
fi
phase_timing "all endpoints ready"

echo "==> Running Playwright browser suite"
# Run one Playwright shard per isolated router. Each process has a normal,
# fixed base URL, avoiding shared process environment or unsupported fixture
# overrides while still allowing the shard count to match machine capacity.
# Each lane gets its OWN host results dir: with PLAYWRIGHT_WORKERS=1 every
# container uses the same ".playwright-artifacts-0" name and Playwright wipes
# its output dir on startup, so sharing one dir let a starting container delete
# traces a sibling was still writing (ENOENT on .trace/.zip, then a timeout).
run_playwright() {
    local lane=$1
    shift
    local -a options=() reporter_options=()
    while [ "$1" != -- ]; do
        options+=("$1")
        shift
    done
    shift
    if [ "${TILLER_TEST_PROTOCOL:-0}" = 1 ]; then
        local event_file="$run_dir/$lane.events"
        : > "$event_file"
        reporter_options=(-e "TILLER_TEST_EVENT_FILE=/run-events/$lane.events"
            -v "$run_dir:/run-events:rw")
    fi
    local reporter="list"
    [ "${TILLER_TEST_PROTOCOL:-0}" != 1 ] || reporter="/tests/reporter.js"
    docker run --rm --network host --name "$run_id-playwright-$lane" \
        "${reporter_options[@]}" "${options[@]}" "$BROWSER_IMAGE" \
        npx playwright test --reporter="$reporter" "$@"
}

pids_file=$(mktemp)
while read -r i router_port mock_port; do
    mkdir -p "$run_dir/playwright-results/worker-$i"
    run_playwright "worker-$i" \
        -e TILLER_BROWSER_BASE_URL="http://127.0.0.1:$router_port" \
        -e TILLER_BROWSER_MOCK_BASE_URL="http://127.0.0.1:$mock_port/v1" \
        -e PLAYWRIGHT_WORKERS=1 \
        -e TILLER_BROWSER_ADMIN_USERNAME=admin \
        -e TILLER_BROWSER_ADMIN_PASSWORD="$password" \
        -e TILLER_FIXTURE_BIN=/usr/local/bin/fixturectl \
        -e TILLER_FIXTURE_DB=/fixture-data/tiller-router.db \
        -v "$run_dir/fixturectl:/usr/local/bin/fixturectl:ro" \
        -v "$run_dir/worker-$i-data:/fixture-data:rw" \
        -v "$run_dir/playwright-results/worker-$i:/tests/test-results" \
        -- "${specs[@]}" --shard="$((i + 1))/$workers" &
    echo "$i $!" >> "$pids_file"
done < "$ports_file"

# Coverage guard: if the ports file came out empty or unreadable, no worker
# shard is launched and the suite would otherwise report PASS having run only
# the activity and first-run lanes (71 of 86 tests silently dropped). Fail loud.
started_shards=$(wc -l < "$pids_file" | tr -d ' ')
if [ "$started_shards" -ne "$workers" ]; then
    echo "FAIL: launched $started_shards worker shards, want $workers (ports file '$ports_file' had $(wc -l < "$ports_file" | tr -d ' ') lines)" >&2
    exit 1
fi

if [ -z "${TILLER_BROWSER_SPECS:-}" ]; then
mkdir -p "$run_dir/playwright-results/activity"
run_playwright activity \
    -e TILLER_BROWSER_BASE_URL="http://127.0.0.1:$activity_router_port" \
    -e TILLER_BROWSER_MOCK_BASE_URL="http://127.0.0.1:$activity_mock_port/v1" \
    -e PLAYWRIGHT_WORKERS=1 \
    -e TILLER_BROWSER_ADMIN_USERNAME=admin \
    -e TILLER_BROWSER_ADMIN_PASSWORD="$password" \
    -e TILLER_FIXTURE_BIN=/usr/local/bin/fixturectl \
    -e TILLER_FIXTURE_DB=/fixture-data/tiller-router.db \
    -v "$run_dir/fixturectl:/usr/local/bin/fixturectl:ro" \
    -v "$run_dir/activity-data:/fixture-data:rw" \
    -v "$run_dir/playwright-results/activity:/tests/test-results" \
    -- activity.spec.js activity-graph.spec.js live-requests.spec.js &
activity_pid=$!
fi

# The first-run lane runs its spec against the credential-free router. The
# spec performs the setup claim itself, so it starts from storageState: none
# (Playwright's global setup skips login when /api/runtime reports
# setup_required). It runs AFTER the parallel shards instead of alongside
# them: on a memory-constrained host, six concurrent Playwright containers
# saturate RAM and the extra Node process spins in its startup poll loop
# without ever launching a browser. Peak concurrency stays at the pre-change
# level, and the lane's own results subdirectory keeps its artifacts separate.
firstrun_status=0
firstrun_lane() {
    mkdir -p "$run_dir/playwright-results/firstrun"
    run_playwright firstrun \
        -e TILLER_BROWSER_BASE_URL="http://127.0.0.1:$firstrun_router_port" \
        -e TILLER_BROWSER_MOCK_BASE_URL="http://127.0.0.1:$firstrun_mock_port/v1" \
        -e PLAYWRIGHT_WORKERS=1 \
        -e TILLER_BROWSER_FIRST_RUN=1 \
        -v "$run_dir/playwright-results/firstrun:/tests/test-results" \
        -- first-run.spec.js
}

playwright_status=0
shard_rcs=()
failing_shards=()
while read -r i pid; do
    if wait "$pid"; then
        shard_rcs+=(0)
    else
        rc=$?
        shard_rcs+=("$rc")
        failing_shards+=("$i")
    fi
done < "$pids_file"
if [ -n "${activity_pid:-}" ]; then
if wait "$activity_pid"; then
    shard_rcs+=(0)
else
    rc=$?
    shard_rcs+=("$rc")
    failing_shards+=("activity")
fi
fi
phase_timing "parallel shards done"
if [ -z "${TILLER_BROWSER_SPECS:-}" ]; then
if firstrun_lane; then
    shard_rcs+=(0)
else
    rc=$?
    shard_rcs+=("$rc")
    failing_shards+=("firstrun")
fi
fi
for rc in "${shard_rcs[@]}"; do
    [ "$rc" -gt "$playwright_status" ] && playwright_status=$rc
done
rm -f "$pids_file"
echo
echo "==> browser suite summary"
echo "    rc:         $playwright_status"
echo "    run log:    $RUN_LOG"
total_elapsed=$(( $(date +%s) - phase_start ))
echo "    total:      ${total_elapsed}s"
if [ "$playwright_status" -ne 0 ]; then
    echo "    artifacts:  $run_dir/playwright-results/  (Playwright traces, error-context.md, screenshots)"
    # Playwright only writes per-test error-context.md / trace.zip for failing
    # tests, so listing the directory enumerates exactly the failing tests
    # without needing to grep run.log for the ✘ lines and correlate their
    # slugs. One bullet per failing test, paths absolute so the agent can
    # read them without joining.
    err_contexts=()
    while IFS= read -r ctx; do
        err_contexts+=("$ctx")
    done < <(find "$run_dir/playwright-results" -mindepth 2 -name 'error-context.md' 2>/dev/null | sort)
    if [ "${#err_contexts[@]}" -gt 0 ]; then
        echo "    per-test error contexts (one per failing test):"
        for ctx in "${err_contexts[@]}"; do
            slug_dir="$(dirname "$ctx")"
            trace="$slug_dir/trace.zip"
            echo "      - $ctx"
            echo "          trace: $trace"
        done
    fi
    first_error=$(grep -m1 -E 'Error: ' "$RUN_LOG" 2>/dev/null | head -c 400 || true)
    [ -n "$first_error" ] && echo "    first error: $first_error"
    if [ "${#failing_shards[@]}" -gt 0 ]; then
        echo
        echo "==> Playwright failed — router logs (failing shards only: ${failing_shards[*]}):" >&2
        for idx in "${failing_shards[@]}"; do
            if [ "$idx" = "activity" ]; then
                log_name="$run_id-router-activity"
            elif [ "$idx" = "firstrun" ]; then
                log_name="$run_id-router-firstrun"
            else
                log_name="$run_id-router-$idx"
            fi
            echo "--- $log_name ---" >&2
            docker logs "$log_name" 2>&1 | tail -n 100 >&2 || true
        done
    else
        echo
        echo "==> Playwright failed — no shard rc captured (router logs unavailable):" >&2
    fi
    exit "$playwright_status"
fi
phase_timing "browser suite complete"
