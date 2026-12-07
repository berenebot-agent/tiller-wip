#!/bin/bash
# Explicitly prune completed unified test runs, keeping the newest N.
set -euo pipefail

keep=${1:?usage: prune-test-runs.sh KEEP}
[[ $keep =~ ^[1-9][0-9]*$ ]] || { echo "keep must be a positive integer" >&2; exit 2; }
repo_root=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
logs="$repo_root/tests/logs"
runs="$logs/runs"
latest=$(readlink -f "$logs/latest" 2>/dev/null || true)
kept=0

while IFS= read -r run; do
    [[ -f "$run/summary.txt" ]] || continue
    if [[ "$run" == "$latest" ]]; then
        ((kept+=1))
        continue
    fi
    if ((kept < keep)); then
        ((kept+=1))
        continue
    fi
    exec {lock_fd}>"$run/.lock"
    if flock -n "$lock_fd"; then
        if ! rm -rf -- "$run"; then
            docker run --rm -v "$runs:/runs:rw" python:3.13-alpine \
                python -c 'import shutil,sys; shutil.rmtree(sys.argv[1])' "/runs/${run##*/}"
        fi
    fi
    exec {lock_fd}>&-
done < <(find "$runs" -mindepth 1 -maxdepth 1 -type d -printf '%T@ %p\n' | sort -rn | cut -d' ' -f2-)
