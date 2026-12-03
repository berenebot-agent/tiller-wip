# Testing

How tests are run, how output is captured, and where to find logs. The short
version: **run a known set of tiers through `./tests/run.sh`, and never re-run a
test just to see the full output — it is always on disk.**

For the tier-by-tier guidance (which tier catches which mistake, and the
run-twice rule for the browser suite), see `AGENTS.md` § "How to test". This
document covers the runner, the log layout, and retention.

## The unified runner

`./tests/run.sh` runs the selected tiers, writes a complete run folder under
`tests/logs/runs/<run-id>/`, and prints only a one-line-per-tier summary to
stdout (cheap for agents and CI).

```bash
./tests/run.sh                      # default preset: unit + vet + runtime
./tests/run.sh --unit --vet         # pick specific tiers
./tests/run.sh --all                # every tier
./tests/run.sh --last               # print the newest run's summary + paths (no run)
./tests/run.sh --exact TestName     # one exact Go test or subtest
./tests/run.sh --unit -run 'TestA|TestB'  # Go's regular-expression filter
./tests/run.sh --full 'package/TestName' # print one saved test diagnostic
./tests/run.sh --prune --keep 20    # reclaim space (runs are kept in full by default)
./tests/run.sh --list               # list tiers, flags and modes
```

Flags select tiers: `--unit --vet --browser --compat --runtime`, or `--all`.
There are **no verbosity flags** — all output levels are always written to disk.

The older per-tier commands (`./tiller-go.sh`, `tests/browser/run.sh`,
`tests/compatibility/run.sh`, `tests/runtime-readonly.sh`) still work and remain
the right tool for a tight edit loop (Tier A: one package or one spec). Use the
runner when you want a known set of tiers with a single summary and guaranteed
detail on disk.

The runner is serial by default. `TILLER_TEST_JOBS=2` runs the browser tier in a
parallel lane while the remaining tiers run serially, which cut wall-clock
112s → 71s on an idle 6-core box. The default of 1 is deliberate: every source
change forces a router-image rebuild, and with that rebuild running alongside,
the host is starved and a timing-sensitive unit test fails. Raise it only on a
large, quiet machine.

`TILLER_TEST_TIMEOUT` bounds each tier (default 600 seconds). Browser shard
count is selected from detected CPU and RAM (`TILLER_BROWSER_WORKERS` overrides
it); Playwright stays serial within each isolated shard. Go package build
parallelism and the Go container memory cap are controlled by
`TILLER_GO_PARALLEL` and `TILLER_GO_MEM` in `tiller-go.sh`.

For a targeted containerized browser run, name only the relevant specs:

```bash
TILLER_BROWSER_SPECS="live-requests.spec.js activity-graph.spec.js" ./tests/browser/run.sh
```

This uses one isolated test shard and skips the additional Activity and
first-run suites. Without this override the normal lanes are unchanged;
`live-requests.spec.js` is included in the Activity lane. Its coverage combines
real routing/logging integration with deterministic request-row lifecycle,
expiry, fallback expansion, recovery, and completed-row-cap checks.

## Tiers

| Tier | What it runs | Typical |
|---|---|---|
| `unit` | `./tiller-go.sh test -count=1 -v ./...` | ~1–3 min |
| `vet` | `./tiller-go.sh vet ./...` | ~2 s |
| `browser` | `tests/browser/run.sh` (Playwright admin UI, incl. first-run lane) | ~2–3 min |
| `compat` | `tests/compatibility/run.sh` (real SDK/CLI probes) | ~2–4 min |
| `runtime` | `tests/runtime-readonly.sh` (read-only rootfs / caps / backup) | ~15 s |

Default preset is `unit + vet + runtime`. Use `--all` for the full sweep.

The compat tier's SDK and Hermes probe images are tagged by a content hash of
their Dockerfile, requirements and probe script, so an unchanged probe is
reused instead of reinstalled on every run; `TILLER_COMPAT_REBUILD=1` forces a
rebuild. The browser tier sizes its Playwright shard count to the host, and
each lane writes its own Playwright results subdirectory;
`TILLER_BROWSER_WORKERS` overrides the shard count.

## Measured baseline and after-runs

Measurements used `./tests/run.sh --all` on a 6-CPU, 20-GiB host with Docker
29.10.1, Go image `golang:1.26.7-alpine` (Go 1.26.7), Node 22.22.2, Python
3.13.5, and 133,097,308 KiB disk available at baseline. The baseline was clean
commit `dbb9b5c62d69afcb9796d3c70c2d9b94b5d51cb9`. Its full per-test timings
and logs are retained under
`tests/logs/runs/20261202T231133-68-unit,vet,browser,compat,runtime/`.
The after-runs used the same machine and command; `TILLER_TEST_JOBS=2` was set
only for the overlapping run. Their per-test timings and diagnostics remain in
the run folders named in `tests/logs/history.tsv`.

| Run | Unit | Vet | Browser | Compat | Runtime | Wall | Checks |
|---|---:|---:|---:|---:|---:|---:|---:|
| Baseline, serial | 18.5s | 2.8s | 155.9s | 37.6s | 10.2s | 225.1s | 1,865 |
| After, serial | 21.8s | 1.0s | 156.1s | 36.8s | 10.5s | 226.4s | 1,866 |
| After, `TILLER_TEST_JOBS=2` | 16.7s | 7.2s | 177.8s | 63.2s | 12.2s | 178.6s | 1,866 |

The serial run did not reduce wall time. Browser overlap measured 1.26× faster
than the baseline, not the 3–5× target. It also slowed compatibility and
browser work, with browser endpoint readiness taking 142s (9s in the baseline)
and 127s in the serial after-run. Keep `TILLER_TEST_JOBS=2` opt-in; the current
measurements do not justify making it the default. Browser shard workers
already run concurrently against isolated data directories. Per-test Go
parallelism remains controlled by the existing Go wrapper; additional
cross-tier or per-test concurrency is deferred until it can be measured
without making the shared test state flaky.

Deferred optimization work and decisions:

- No per-container memory ceiling or RAM-backed scratch was added. The current
  metadata records host RAM, but these runs did not capture container peak
  memory; a cap without that measurement could make Chromium or the router
  fail under load. Capture per-container peaks before choosing a fraction or
  tmpfs size.
- The browser first-run lane remains serial after the normal shards (two
  checks), because prior runs showed extra concurrent Chromium startup can
  starve the host. The browser worker count remains host-sized and overridable.
- The measured suite has no safe 3×–5× infrastructure-only speedup: the
  browser tier dominates wall time, while its state is isolated per shard.
  Larger gains need a separately measured plan for parallelizing browser test
  bodies or changing the coverage shape; neither was attempted here.

The baseline had one browser failure: the `/` hotkey focus assertion in
`admin.spec.js`. Both after-runs recorded that failure plus a failure in the
unique virtual-model target refresh case. The runner preserved all diagnostics;
neither test nor assertion was changed to improve the timing result. The
after-run count is one higher because `TestReportHelpers` adds a check for the
new assertion and diagnostic helpers.

### Current checkout performance check (2026-12-03)

I measured the current checkout (`e35d6510b9c80326b537c833145a8a5e273eeb43`)
with `./tests/run.sh --all` on the same 6-CPU, 20-GiB agentbox and warm Docker
and Go caches. The serial baseline is
`tests/logs/runs/20261202T235710-2-unit,vet,browser,compat,runtime/`; the
serial follow-up is
`tests/logs/runs/20261203T000203-2-unit,vet,browser,compat,runtime/`; the
overlap measurement used `TILLER_TEST_JOBS=2` and is
`tests/logs/runs/20261203T000601-2-unit,vet,browser,compat,runtime/`. These
folders retain each test's timing and full diagnostics. Browser runs used four
isolated shards, each with one Playwright worker.

| Run | Unit | Vet | Browser | Compat | Runtime | Wall | Result |
|---|---:|---:|---:|---:|---:|---:|---|
| Baseline, serial | 16.1s | 0.9s | 153.6s | 36.4s | 10.4s | 217.6s | 1,862 pass, 1 fail, 3 skip |
| Follow-up, serial | 16.8s | 0.9s | 161.6s | 37.2s | 10.2s | 226.8s | 1,861 pass, 2 fail, 3 skip |
| Opt-in browser overlap | 20.5s | 2.1s | 166.0s | 56.6s | 15.0s | 166.0s | 1,861 pass, 2 fail, 3 skip |

The opt-in overlap cut wall time by 23.7% (1.31×) against the measured
baseline, below the 3×–5× goal. It also slowed the browser, compatibility, and
runtime tiers; keep it opt-in. The two browser failures repeated in both
follow-ups: the `/` hotkey focus assertion and the unique virtual-target
combobox assertion. No tests, assertions, or skips were changed.

Phase timing shows the four browser shards dominate: router setup and readiness
took about 17 seconds in the serial baseline, while shard execution took about
124 seconds. Readiness already runs concurrently. The admin specs share a
mutable router database within each shard, so increasing Playwright workers per
shard is not safe until each test gets isolated state. The existing four shards
already have separate router data directories and dynamically allocated
ports. Further speedups require that isolation work and measurement; this
change does not claim the 3×–5× target was reached.

The browser phase timing label now names the work actually being timed
(`parallel browser shards`) and records the first-run lane duration before
reporting errors. Earlier output called the full browser shard duration
`all endpoints ready`, which obscured the actual cost center.

## Run folder layout

Every run produces a folder named `<UTC timestamp>-<pid>-<tiers>`:

```
tests/logs/runs/20261004T061115-1688700-unit,vet/
  summary.txt      L1: counts, per-tier result + elapsed + first failures + path
  failures.txt     L2: every failure with test identity and source location
  tests.txt        test identity, status, elapsed, and saved detail path
  timings.txt      tier/per-test elapsed and browser phase timings
  raw.log          complete unfiltered tier output; full.log links to it
  detail/<tier>/*  one diagnostic log per test identity
  meta.txt         run id, tiers, git state, resources, and tool versions
  unit/out.log     engine output for the unit tier
  browser/out.log  (+ playwright-results/ preserved on failure)
```

- **L1** is what reaches stdout. Deliberately terse; on failure it inlines the
  failing tier's first error.
- **L2** (`failures.txt`) is the first stop after a failed run. `tests.txt`
  maps each identity to its status and diagnostic file. Use
  `./tests/run.sh --full TEST` to print that saved diagnostic. Never re-run a
  test just to see more detail.
- **L3** (`detail/` and `raw.log`) contains each test's records and each tier's
  full captured output. `full.log` is a compatibility symlink to `raw.log`.

## Reading logs without re-running

`tests/logs/latest` is a symlink to the newest run folder:

```bash
cat  tests/logs/latest/summary.txt           # pass/fail overview
cat  tests/logs/latest/timings.txt           # slowest tests first
cat  tests/logs/latest/meta.txt              # which commit was tested
tail -n 200 tests/logs/latest/unit/out.log   # raw tail of the unit tier
grep -n '--- FAIL' tests/logs/latest/full.log
```

`./tests/run.sh --last` prints the newest summary, the exact paths, and the most
recent ledger entries in one shot.

For a failed browser run, the full output is `browser/out.log` and the Playwright
artifacts (`trace.zip`, `error-context.md`, screenshots) are under
`browser/playwright-results/` — preserved on failure, auto-removed on success.

## Retention

Runs are **retained in full** — `tests/run.sh` does not prune automatically, so
an earlier run is always available to dig into. Reclaim space explicitly:

```bash
./tests/run.sh --prune --keep 20
```

The browser and compatibility runners still prune their *own* transient
artifacts (`tiller-browser-*`, `compat/*-compat.log`, `tiller-go/*.log`) via
`tests/scripts/prune-test-logs.sh` with their own caps.

`tests/logs/history.tsv` is an append-only ledger (timestamp, SHA, branch, dirty
state, tiers, result, elapsed, run dir) that survives pruning — use it for
trends and regression hunting:

```bash
column -t tests/logs/history.tsv | tail -20
```

The prune script never removes the ledger or the `latest` symlink.

## CI

CI (`.github/workflows/ci.yml`) runs on native Go, not the Docker runner, for
speed. Each step in the `go` job tees its full output to `ci-logs/` and the
folder is uploaded as the `ci-logs` artifact with `if: always()`, so a failed
run's full log is downloadable without re-running.

## Writing tests

- Go tests are **in-package**: `internal/<pkg>/<name>_test.go`. There is no
  `tests/unit/` tree in this repo.
- Keep tests deterministic and use local mock upstreams (`httptest` servers, or
  the Python mock in `tests/compatibility/mock_upstream.py`). Never call a real
  provider or the network.
- Browser coverage is a spec in `tests/browser/*.spec.js`, added to the matching
  lane in `tests/browser/run.sh`: the sharded list, the activity lane, or the
  env-gated first-run lane (`TILLER_BROWSER_FIRST_RUN=1`, a router with no admin
  credentials that the spec claims through the setup page).
- Never include provider credentials, client keys, session cookies, prompts,
  response bodies, or private deployment data in tests or logs. Detailed error
  logging stays disabled by default in tests.
- Prefer the smallest tier that catches the regression (see AGENTS.md § "Test
  tiers").
