#!/bin/sh
# TLS reverse-proxy smoke for trusted headers, Secure cookies, CSRF, and SSE.
# Also covers the stock local path: no trusted proxies or public URL, an
# HTTPS-terminating proxy forwarding plain HTTP, and a browser-style HTTPS
# Origin accepted only with Sec-Fetch-Site: same-origin.
set -eu

repo_dir=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
network_name="tiller-proxy-smoke-$$"
router_name="tiller-proxy-router-$$"
proxy_name="tiller-proxy-nginx-$$"
stock_router_name="tiller-proxy-stock-router-$$"
stock_proxy_name="tiller-proxy-stock-nginx-$$"
password="proxy-smoke-password-$$"
state_dir=$(mktemp -d)
data_dir="$state_dir/data"
stock_data_dir="$state_dir/data-stock"
stock_conf="$state_dir/nginx-stock.conf"
stock_cookie_jar="$state_dir/cookies-stock"
stock_headers_file="$state_dir/headers-stock"
stock_body_file="$state_dir/body-stock"
cert_dir="$state_dir/certs"
cookie_jar="$state_dir/cookies"
headers_file="$state_dir/headers"
body_file="$state_dir/body"
proxy_port=${TILLER_PROXY_SMOKE_PORT:-$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}
base="https://127.0.0.1:$proxy_port"
stock_port=${TILLER_PROXY_STOCK_PORT:-$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')}
stock_base="https://127.0.0.1:$stock_port"
host_uid=$(id -u)
host_gid=$(id -g)

cleanup() {
	docker rm -f "$proxy_name" "$router_name" "$stock_proxy_name" "$stock_router_name" >/dev/null 2>&1 || true
	docker network rm "$network_name" >/dev/null 2>&1 || true
	docker run --rm -v "$data_dir:/d" --user root alpine chown -R "$host_uid:$host_gid" /d >/dev/null 2>&1 || true
	docker run --rm -v "$stock_data_dir:/d" --user root alpine chown -R "$host_uid:$host_gid" /d >/dev/null 2>&1 || true
	# Teardown must not fail the run (chown-back helper above can fail
	# transiently, leaving the dir owned by 65532 and rm would EPERM).
	rm -rf "$state_dir" || true
}
trap cleanup EXIT INT TERM

mkdir -p "$data_dir" "$stock_data_dir" "$cert_dir"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=localhost' \
	-keyout "$cert_dir/key.pem" -out "$cert_dir/cert.pem" >/dev/null 2>&1

docker network create "$network_name" >/dev/null
trusted_proxy=$(docker network inspect -f '{{(index .IPAM.Config 0).Subnet}}' "$network_name")
docker run --rm -v "$data_dir:/d" --user root alpine chown 65532:65532 /d

. "$repo_dir/tests/scripts/build-router.sh"

docker run --rm -d --name "$router_name" --network "$network_name" --network-alias router \
	-v "$data_dir:/data" \
	-e TILLER_USERNAME=admin \
	-e TILLER_PASSWORD="$password" \
	-e TILLER_DATA_DIR=/data \
	-e TILLER_LISTEN_ADDR=:8080 \
	-e TILLER_TRUSTED_PROXY="$trusted_proxy" \
	-e TILLER_MODELS_DEV_ENABLED=false \
	"$ROUTER_IMAGE" >/dev/null

docker run --rm -d --name "$proxy_name" --network "$network_name" --network-alias proxy \
	-p "127.0.0.1:$proxy_port:8443" \
	-v "$repo_dir/tests/reverse-proxy-nginx.conf:/etc/nginx/nginx.conf:ro" \
	-v "$cert_dir:/certs:ro" \
	nginx:alpine >/dev/null

ready=0
i=0
while [ "$i" -lt 60 ]; do
	if curl -kfsS "$base/health/ready" >/dev/null 2>&1; then
		ready=1
		break
	fi
	i=$((i + 1))
	sleep 1
done
[ "$ready" -eq 1 ] || { docker logs "$router_name" >&2 || true; docker logs "$proxy_name" >&2 || true; echo 'FAIL: HTTPS proxy never became ready' >&2; exit 1; }

curl -kfsS -D "$headers_file" -o "$body_file" -c "$cookie_jar" \
	-H 'Content-Type: application/json' \
	-d "{\"username\":\"admin\",\"password\":\"$password\"}" \
	"$base/api/admin/session"
grep -i '^set-cookie:' "$headers_file" | grep -q '; Secure' || { echo 'FAIL: trusted HTTPS proxy cookie is not Secure' >&2; exit 1; }
csrf=$(sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p' "$body_file")
[ -n "$csrf" ] || { echo 'FAIL: login response has no CSRF token' >&2; exit 1; }

settings_status=$(curl -ksS -o /dev/null -w '%{http_code}' -b "$cookie_jar" \
	-H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
	-X PUT -d '{"default_retention_days":30}' "$base/api/admin/settings")
[ "$settings_status" = 204 ] || { echo "FAIL: proxied CSRF mutation returned $settings_status" >&2; exit 1; }

provider=$(curl -kfsS -b "$cookie_jar" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
	-d '{"name":"proxy-upstream","type":"generic-openai","base_url":"http://proxy:8081/v1"}' \
	"$base/api/admin/providers")
provider_id=$(printf '%s' "$provider" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
models=$(curl -kfsS -b "$cookie_jar" "$base/api/admin/providers/$provider_id/models")
model_id=$(printf '%s' "$models" | python3 -c 'import json,sys; print(json.load(sys.stdin)["data"][0]["id"])')

client=$(curl -kfsS -b "$cookie_jar" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
	-d '{"name":"proxy-smoke-client"}' "$base/api/admin/client-keys")
client_id=$(printf '%s' "$client" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
client_secret=$(printf '%s' "$client" | python3 -c 'import json,sys; print(json.load(sys.stdin)["secret"])')
permission_status=$(curl -ksS -o /dev/null -w '%{http_code}' -b "$cookie_jar" \
	-H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' -X PUT \
	-d "{\"defaults\":[],\"permissions\":[{\"kind\":\"real\",\"model_id\":\"$model_id\",\"enabled\":true}]}" \
	"$base/api/admin/client-keys/$client_id/permissions")
[ "$permission_status" = 204 ] || { echo "FAIL: permission update returned $permission_status" >&2; exit 1; }

stream=$(curl -kfsSN --max-time 10 -H "Authorization: Bearer $client_secret" -H 'Content-Type: application/json' \
	-d '{"model":"proxy-upstream/mock-model","stream":true,"messages":[{"role":"user","content":"hello"}]}' \
	"$base/v1/chat/completions")
printf '%s' "$stream" | grep -q 'data: ' || { echo 'FAIL: proxied SSE returned no data event' >&2; exit 1; }
printf '%s' "$stream" | grep -q '\[DONE\]' || { echo 'FAIL: proxied SSE returned no completion marker' >&2; exit 1; }

# Stock local scenario: no TILLER_TRUSTED_PROXY and no TILLER_PUBLIC_URL. The
# proxy terminates HTTPS and forwards plain HTTP, preserving the full Host
# ($http_host, including the test port). A browser-style login (HTTPS Origin)
# is denied without Fetch Metadata and accepted with it; the session cookie
# stays non-Secure because no trusted signal or explicit flag is configured.
docker run --rm -v "$stock_data_dir:/d" --user root alpine chown 65532:65532 /d >/dev/null 2>&1 || true
sed -e 's|http://router:8080|http://router-stock:8080|g' -e 's|listen 8443 ssl;|listen 8444 ssl;|' -e 's|proxy_set_header Host $host;|proxy_set_header Host $http_host;|' "$repo_dir/tests/reverse-proxy-nginx.conf" > "$stock_conf"
docker run --rm -d --name "$stock_router_name" --network "$network_name" --network-alias router-stock \
	-v "$stock_data_dir:/data" \
	-e TILLER_USERNAME=admin \
	-e TILLER_PASSWORD="$password" \
	-e TILLER_DATA_DIR=/data \
	-e TILLER_LISTEN_ADDR=:8080 \
	-e TILLER_MODELS_DEV_ENABLED=false \
	"$ROUTER_IMAGE" >/dev/null
docker run --rm -d --name "$stock_proxy_name" --network "$network_name" --network-alias stock-proxy \
	-p "127.0.0.1:$stock_port:8444" \
	-v "$stock_conf:/etc/nginx/nginx.conf:ro" \
	-v "$cert_dir:/certs:ro" \
	nginx:alpine >/dev/null
ready=0
i=0
while [ "$i" -lt 60 ]; do
	if curl -kfsS "$stock_base/health/ready" >/dev/null 2>&1; then
		ready=1
		break
	fi
	i=$((i + 1))
	sleep 1
done
[ "$ready" -eq 1 ] || { docker logs "$stock_router_name" >&2 || true; docker logs "$stock_proxy_name" >&2 || true; echo 'FAIL: stock HTTPS proxy never became ready' >&2; exit 1; }
login_body="{\"username\":\"admin\",\"password\":\"$password\"}"
no_fetch_status=$(curl -ksS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H "Origin: https://127.0.0.1:$stock_port" -d "$login_body" "$stock_base/api/admin/session")
[ "$no_fetch_status" = 400 ] || { echo "FAIL: stock https-origin login without fetch metadata returned $no_fetch_status, want 400" >&2; exit 1; }
wrong_port_status=$(curl -ksS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H 'Origin: https://127.0.0.1:1' -H 'Sec-Fetch-Site: same-origin' -d "$login_body" "$stock_base/api/admin/session")
[ "$wrong_port_status" = 400 ] || { echo "FAIL: stock https-origin login from wrong port returned $wrong_port_status, want 400" >&2; exit 1; }
curl -kfsS -D "$stock_headers_file" -o "$stock_body_file" -c "$stock_cookie_jar" \
	-H 'Content-Type: application/json' \
	-H "Origin: https://127.0.0.1:$stock_port" -H 'Sec-Fetch-Site: same-origin' \
	-d "$login_body" \
	"$stock_base/api/admin/session"
grep -i '^set-cookie:' "$stock_headers_file" | grep -q 'tiller_admin_session=' || { echo 'FAIL: stock login did not set a session cookie' >&2; exit 1; }
if grep -i '^set-cookie:' "$stock_headers_file" | grep -q '; Secure'; then
	echo 'FAIL: stock login unexpectedly marked the session cookie Secure without a trusted signal or explicit flag' >&2
	exit 1
fi
stock_csrf=$(sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p' "$stock_body_file")
[ -n "$stock_csrf" ] || { echo 'FAIL: stock login response has no CSRF token' >&2; exit 1; }
stock_settings_status=$(curl -ksS -o /dev/null -w '%{http_code}' -b "$stock_cookie_jar" \
	-H "X-CSRF-Token: $stock_csrf" -H 'Content-Type: application/json' \
	-H "Origin: https://127.0.0.1:$stock_port" -H 'Sec-Fetch-Site: same-origin' \
	-X PUT -d '{"default_retention_days":30}' "$stock_base/api/admin/settings")
[ "$stock_settings_status" = 204 ] || { echo "FAIL: stock proxied CSRF mutation returned $stock_settings_status" >&2; exit 1; }
echo 'PASS: stock local login behind terminating HTTPS proxy (https Origin + same-origin fetch metadata, no trusted proxy)'
[ -z "$(docker port "$stock_router_name")" ] || { echo 'FAIL: stock router unexpectedly published a direct host port' >&2; exit 1; }

[ -z "$(docker port "$router_name")" ] || { echo 'FAIL: router unexpectedly published a direct host port' >&2; exit 1; }
echo 'PASS: TLS proxy, Secure cookie, CSRF, private router port, and client SSE'
