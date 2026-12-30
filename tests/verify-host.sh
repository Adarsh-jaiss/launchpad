#!/bin/sh
# Verify the exact local checkout with disposable containers and fixture data.
# No live Cloudflare credentials, OAuth tokens or hosted databases are used.
set -eu
cd "$(dirname "$0")/.."
for tool in docker node npm go psql openssl curl; do
    command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
done
docker info --format '{{.ServerVersion}}' >/dev/null
work=$(mktemp -d)
prefix="lp-verify-$(openssl rand -hex 6)"
network=
db=
app=
preview=
cleanup() {
    for id in "$app" "$preview" "$db"; do
        if [ -n "$id" ]; then docker rm -fv "$id" >/dev/null 2>&1 || true; fi
    done
    if [ -n "$network" ]; then docker network rm "$network" >/dev/null 2>&1 || true; fi
    docker image rm "$prefix:live" "$prefix:preview" >/dev/null 2>&1 || true
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
port() {
    docker port "$1" "$2/tcp" | awk -F: '/^127\.0\.0\.1:/ {print $NF; exit}'
}
network=$(docker network create "$prefix")
password=$(openssl rand -hex 24)
db=$(docker run -d --network "$network" --network-alias db -p 127.0.0.1::5432 \
    -e POSTGRES_USER=launchpad -e POSTGRES_DB=launchpad_test -e POSTGRES_PASSWORD="$password" postgres:16-alpine)
dbport=$(port "$db" 5432)
test -n "$dbport"
tries=0
until docker exec "$db" pg_isready -h 127.0.0.1 -U launchpad -d launchpad_test >/dev/null; do
    tries=$((tries+1))
    if [ "$tries" -ge 60 ]; then echo 'Disposable PostgreSQL did not start' >&2; exit 1; fi
    sleep 1
done
go vet ./...
TEST_DATABASE_URL="postgres://launchpad:$password@127.0.0.1:$dbport/launchpad_test?sslmode=disable" go test -race -count=1 ./...
node --test cloudflare/*.test.mjs
docker build --target preview -t "$prefix:preview" .
preview=$(docker run -d -p 127.0.0.1::8080 "$prefix:preview")
previewport=$(port "$preview" 8080)
test -n "$previewport"
curl -fsS --retry 10 --retry-all-errors --retry-delay 1 --max-time 5 "http://127.0.0.1:$previewport/" -o "$work/index.html"
npm install --prefix "$work" --ignore-scripts --no-audit --no-fund jsdom@26.1.0
NODE_PATH="$work/node_modules" node tests/preview.cjs "$work/index.html"
docker build --target live --platform linux/amd64 -t "$prefix:live" .
# Use an isolated network and probe from a separate container. The app's
# registered callback and redirects must use the requested HTTPS hostname.
app=$(docker run -d --platform linux/amd64 --network "$network" --network-alias app \
    -e DATABASE_URL="postgres://launchpad:$password@db:5432/launchpad_test?sslmode=disable" \
    -e BASE_URL=https://launchpad.sixteenlabs.space -e PRODUCTION=true -e GITHUB_AUTH_MODE=oauth \
    -e GITHUB_OWNER_ID=123 -e GITHUB_CLIENT_ID=fixture -e GITHUB_CLIENT_SECRET=fixture \
    -e SESSION_SECRET="$(openssl rand -base64 32)" -e ENCRYPTION_KEY="$(openssl rand -base64 32)" "$prefix:live")
docker run --rm --network "$network" -i \
    --mount "type=bind,source=$PWD/cloudflare/smoke.mjs,target=/check/smoke.mjs,readonly" \
    node:22-alpine node --input-type=module <<'JS'
import {smoke} from "/check/smoke.mjs";
const send=(url,opts)=>fetch(new URL(url.pathname,"http://app:8080"),opts);
for(let i=0;i<30;i++){
    if(await fetch("http://app:8080/readyz").then(r=>r.ok).catch(()=>false))break;
    await new Promise(done=>setTimeout(done,1000));
}
await smoke("https://launchpad.sixteenlabs.space",send,{local:true});
JS
echo 'Local backend, PostgreSQL, preview, live image and OAuth redirect checks passed.'
