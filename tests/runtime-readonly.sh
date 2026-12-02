#!/bin/sh
# Runtime read-only root filesystem test for tiller-router.
#
# Verifies the production image runs correctly under the deployment runtime
# settings from docker-compose.yml: read-only root, /tmp tmpfs, all caps
# dropped, no-new-privileges, non-root UID/GID 65532, and a bind-mounted
# /data. Also exercises the authenticated SQLite backup export.
#
# Modeled on tests/compatibility/run.sh (shell, set -eu, cleanup trap,
# host networking, env-var admin credentials, builds tiller-router:dev).
set -eu

assert_failure() {
    printf 'ASSERT tests/runtime-readonly.sh:%s: %s\n' "$1" "$2" >&2
}

# When wrapped by tests/run.sh, capture all output to the tier's out.log so
# the unified run folder has a complete L3 record. When run directly,
# behavior is unchanged (stdout only, no file written).
if [ -n "${TILLER_TEST_DIR:-}" ]; then
    mkdir -p "$TILLER_TEST_DIR"
    exec >"$TILLER_TEST_DIR/out.log" 2>&1
fi

repo_dir=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
name=tiller-runtime-readonly-$$
password=runtime-readonly-test-password

# Dynamically allocated ports. A fixed port collides with a second concurrent
# run of this tier (and with anything else already bound); every other test
# runner here allocates via this helper.
probe_port() {
    python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()'
}
port=$(probe_port)
base="http://127.0.0.1:$port"

cleanup() {
    docker rm -f "$name" >/dev/null 2>&1 || true
    if [ -n "${data_dir:-}" ]; then
        docker run --rm -v "$data_dir:/d" --user root alpine chown -R "${host_uid:-0}:${host_gid:-0}" /d >/dev/null 2>&1 || true
        # Teardown must not fail the run (the chown-back helper above can fail
        # transiently, leaving the dir owned by 65532 and rm would EPERM).
        rm -rf "$data_dir" || true
    fi
    [ -z "${cookie_jar:-}" ] || rm -f "$cookie_jar"
    [ -z "${backup_file:-}" ] || rm -f "$backup_file"
}
trap cleanup EXIT INT TERM
cleanup

data_dir=$(mktemp -d)
cookie_jar=$(mktemp)
backup_file=$(mktemp)
host_uid=$(id -u)
host_gid=$(id -g)

# Host dir for the /data bind mount, owned by the non-root runtime user.
if ! chmod 700 "$data_dir"; then
    assert_failure "$LINENO" "unable to set /data test mount mode: expected 0700, got failure"
    exit 1
fi
if ! chown 65532:65532 "$data_dir" 2>/dev/null &&
    ! sudo -n chown 65532:65532 "$data_dir" 2>/dev/null &&
    ! docker run --rm --user 0:0 -v "$data_dir:/data" alpine:3.20 \
        chown 65532:65532 /data >/dev/null 2>&1; then
    assert_failure "$LINENO" "unable to chown /data test mount: expected 65532:65532, got failure"
    exit 1
fi

echo "==> Building tiller-router:dev"
. "$repo_dir/tests/scripts/build-router.sh"

echo "==> Starting container with deployment runtime settings"
docker run --rm -d --name "$name" --network host \
    --read-only \
    --tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777 \
    --cap-drop ALL \
    --security-opt no-new-privileges:true \
    --user 65532:65532 \
    -v "$data_dir:/data" \
    -e TILLER_USERNAME=admin \
    -e TILLER_PASSWORD="$password" \
    -e TILLER_LISTEN_ADDR="127.0.0.1:$port" \
    -e TILLER_DATA_DIR=/data \
    -e TILLER_TRUSTED_PROXY=127.0.0.0/8 \
    "$ROUTER_IMAGE" >/dev/null

echo "==> Waiting for readiness"
ready=0
i=0
while [ "$i" -lt 60 ]; do
    if curl -fsS "$base/health/ready" >/dev/null 2>&1; then
        ready=1
        break
    fi
    i=$((i + 1))
    sleep 1
done
if [ "$ready" -ne 1 ]; then
    assert_failure "$LINENO" "container readiness expected ready, got timeout"
    exit 1
fi
echo "    ready after ${i}s"

echo "==> Health endpoints"
live_code=$(curl -s -o /dev/null -w '%{http_code}' "$base/health/live")
ready_code=$(curl -s -o /dev/null -w '%{http_code}' "$base/health/ready")
echo "    /health/live  -> $live_code"
echo "    /health/ready -> $ready_code"
[ "$live_code" = "200" ] || { assert_failure "$LINENO" "/health/live expected 200, got $live_code"; exit 1; }
[ "$ready_code" = "200" ] || { assert_failure "$LINENO" "/health/ready expected 200, got $ready_code"; exit 1; }

echo "==> Migrations/startup wrote to /data bind mount"
if [ ! -f "$data_dir/tiller-router.db" ] && ! docker run --rm --user 0:0 \
    -v "$data_dir:/data" alpine:3.20 test -f /data/tiller-router.db; then
    assert_failure "$LINENO" "tiller-router.db expected under /data, got missing"
    exit 1
fi
echo "    $data_dir/tiller-router.db present"
if [ ! -f "$data_dir/activity.db" ] && ! docker run --rm --user 0:0 \
    -v "$data_dir:/data" alpine:3.20 test -f /data/activity.db; then
    assert_failure "$LINENO" "activity.db expected under /data, got missing"
    exit 1
fi
echo "    $data_dir/activity.db present"
# Audit is folded into the core database; there must be no separate audit.db.
if [ -f "$data_dir/audit.db" ]; then
    assert_failure "$LINENO" "separate audit.db expected absent, got present"
    exit 1
fi
echo "    no separate audit.db"

echo "==> docker inspect runtime settings"
ro=$(docker inspect -f '{{.HostConfig.ReadonlyRootfs}}' "$name")
capdrop=$(docker inspect -f '{{.HostConfig.CapDrop}}' "$name")
secopt=$(docker inspect -f '{{.HostConfig.SecurityOpt}}' "$name")
echo "    ReadonlyRootfs=$ro"
echo "    CapDrop=$capdrop"
echo "    SecurityOpt=$secopt"
[ "$ro" = "true" ] || { assert_failure "$LINENO" "ReadonlyRootfs expected true, got $ro"; exit 1; }
echo "$capdrop" | grep -q 'ALL' || { assert_failure "$LINENO" "CapDrop expected ALL, got $capdrop"; exit 1; }
echo "$secopt" | grep -q 'no-new-privileges' || { assert_failure "$LINENO" "SecurityOpt expected no-new-privileges, got $secopt"; exit 1; }

echo "==> Authenticated backup export"
login=$(curl -s -c "$cookie_jar" -H 'Content-Type: application/json' \
    -d "{\"username\":\"admin\",\"password\":\"$password\"}" \
    "$base/api/admin/session")
csrf=$(printf '%s' "$login" | sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p')
[ -n "$csrf" ] || { assert_failure "$LINENO" "csrf token expected non-empty, got empty"; exit 1; }
backup_code=$(curl -s -b "$cookie_jar" -o "$backup_file" -w '%{http_code}' \
    "$base/api/admin/backup/export")
echo "    backup export -> $backup_code"
[ "$backup_code" = "200" ] || { assert_failure "$LINENO" "backup export expected 200, got $backup_code"; exit 1; }
header=$(head -c 15 "$backup_file")
echo "    backup header: $header"
[ "$header" = "SQLite format 3" ] || { assert_failure "$LINENO" "backup header expected SQLite format 3, got $header"; exit 1; }
if [ ! -d "$data_dir/backups" ] && ! docker run --rm --user 0:0 \
    -v "$data_dir:/data" alpine:3.20 test -d /data/backups; then
    assert_failure "$LINENO" "backup directory expected under /data, got missing"
    exit 1
fi

echo "==> Write behavior demonstration (read-only shell container, identical flags)"
# The scratch image has no shell, so the authoritative read-only check is
# docker inspect (ReadonlyRootfs=true) above. This one-off alpine container
# with identical flags demonstrates the flags themselves: /tmp writable,
# root filesystem not.
if docker run --rm --read-only \
    --tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777 \
    --cap-drop ALL \
    --security-opt no-new-privileges:true \
    --user 65532:65532 \
    --entrypoint /bin/sh \
    alpine:3.20 -c 'touch /tmp/x && ! touch /root-test'; then
    echo "    /tmp writable, /root-test rejected (read-only root in effect)"
else
    assert_failure "$LINENO" "read-only write demonstration expected /tmp writable and root read-only, got failure"
    exit 1
fi

echo "==> Default (adoption-first) posture: root-at-boot self-heals a fresh ./data"
# The default image has no baked-in `user:` (root at boot); the new defaults
# in docker-compose.yml enable read-only rootfs, the /tmp tmpfs, and
# no-new-privileges. Those are all compatible with the in-process Go
# privdrop (chown lives on the bind mount, setuid happens before no-new-
# privileges is enforced for the runtime, and /tmp is a writable tmpfs).
# A fresh bind mount created by rootful Docker is root-owned; the drop
# must chown it to 65532:65532 and the running process must be non-root
# after boot.
default_dir=$(mktemp -d)
default_port=$(probe_port)
dc=dropped-$$
docker run --rm -d --name "$dc" --network host \
    --read-only \
    --tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777 \
    --security-opt no-new-privileges:true \
    -v "$default_dir:/data" \
    -e TILLER_USERNAME=admin \
    -e TILLER_PASSWORD="$password" \
    -e TILLER_LISTEN_ADDR="127.0.0.1:$default_port" \
    -e TILLER_DATA_DIR=/data \
    "$ROUTER_IMAGE" >/dev/null
ready=0
i=0
while [ "$i" -lt 60 ]; do
    if curl -fsS "http://127.0.0.1:$default_port/health/ready" >/dev/null 2>&1; then
        ready=1
        break
    fi
    i=$((i + 1))
    sleep 1
done
docker rm -f "$dc" >/dev/null 2>&1 || true
if [ "$ready" -ne 1 ]; then
    assert_failure "$LINENO" "default posture readiness expected ready, got timeout"
    rm -rf "$default_dir" || true
    exit 1
fi
owner=$(docker run --rm -v "$default_dir:/d:ro" --user root alpine stat -c '%u:%g' /d/tiller-router.db)
echo "    fresh ./data -> $owner (owner of tiller-router.db)"
[ "$owner" = "65532:65532" ] || {
    assert_failure "$LINENO" "fresh data owner expected 65532:65532, got $owner"
    rm -rf "$default_dir" || true
    exit 1
}
# Verify the running process is non-root after the drop. The image has no
# shell, so the standard `ps`/`id` route is unavailable; instead, attach
# a sidecar container to the same network namespace and use Alpine's
# /proc/1/status parser. (We can't `docker exec` into the scratch image
# because there's no shell.)
probe_dir=$(mktemp -d)
proc_port=$(probe_port)
pc=probe-$$
docker run --rm -d --name "$pc" --network host \
    --read-only \
    --tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777 \
    --security-opt no-new-privileges:true \
    -v "$probe_dir:/data" \
    -e TILLER_USERNAME=admin \
    -e TILLER_PASSWORD="$password" \
    -e TILLER_LISTEN_ADDR="127.0.0.1:$proc_port" \
    -e TILLER_DATA_DIR=/data \
    "$ROUTER_IMAGE" >/dev/null
probe_ready=0
i=0
while [ "$i" -lt 60 ]; do
    if curl -fsS "http://127.0.0.1:$proc_port/health/ready" >/dev/null 2>&1; then
        probe_ready=1
        break
    fi
    i=$((i + 1))
    sleep 1
done
if [ "$probe_ready" -ne 1 ]; then
    assert_failure "$LINENO" "probe readiness expected ready, got timeout"
    docker rm -f "$pc" >/dev/null 2>&1 || true
    rm -rf "$default_dir" "$probe_dir" || true
    exit 1
fi
# The tiller-router process is the only one inside the container, so
# its PID 1 /proc/<pid>/status is what we want. We can't list PIDs from
# outside the container, but the entrypoint command is /tiller-router
# (ENTRYPOINT in the Dockerfile), so PID 1 is the router. Read
# /proc/1/status from a sidecar that shares the pid namespace.
spc=sidecar-$$
docker run --rm -d --name "$spc" \
    --pid=container:"$pc" \
    --network container:"$pc" \
    alpine:3.20 sleep 30 >/dev/null
proc_uid=$(docker exec "$spc" awk '/^Uid:/{print $2; exit}' /proc/1/status 2>/dev/null || true)
docker rm -f "$spc" >/dev/null 2>&1 || true
docker rm -f "$pc" >/dev/null 2>&1 || true
docker run --rm -v "$probe_dir:/d" --user root alpine chown -R "$host_uid:$host_gid" /d >/dev/null 2>&1 || true
rm -rf "$probe_dir" || true
echo "    /proc/1 Uid -> $proc_uid"
[ "$proc_uid" = "65532" ] || {
    assert_failure "$LINENO" "process uid expected 65532 after drop, got $proc_uid"
    docker run --rm -v "$default_dir:/d" --user root alpine chown -R "$host_uid:$host_gid" /d >/dev/null 2>&1 || true
    rm -rf "$default_dir" || true
    exit 1
}
docker run --rm -v "$default_dir:/d" --user root alpine chown -R "$host_uid:$host_gid" /d >/dev/null 2>&1 || true
rm -rf "$default_dir" || true

echo "PASS: all runtime read-only checks passed"
