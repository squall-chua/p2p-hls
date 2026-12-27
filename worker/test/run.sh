#!/bin/sh
# Runs the Go signaling tests against the Worker in Cloudflare's local runtime.
set -eu
cd "$(dirname "$0")/.."
port=${PORT:-8787}
export WRANGLER_SEND_METRICS=false
tmp=$(mktemp -d)
log=$tmp/log
if curl -sf "http://127.0.0.1:$port/healthz" >/dev/null; then
  echo "port $port is already in use; set PORT" >&2
  exit 1
fi
node_modules/.bin/wrangler dev test/entry.ts --ip 127.0.0.1 --port "$port" --inspector-port 0 --persist-to "$tmp/state" --var SIGNALING_TOKEN:s3cret >"$log" 2>&1 &
pid=$!
trap 'kill $pid 2>/dev/null || true; wait $pid 2>/dev/null || true; rm -rf "$tmp"' EXIT
i=0
until curl -sf "http://127.0.0.1:$port/healthz" >/dev/null; do
  i=$((i + 1))
  if [ $i -gt 60 ] || ! kill -0 $pid 2>/dev/null; then
    cat "$log" >&2
    exit 1
  fi
  sleep 1
done
cd ..
export SIGNALING_WORKER_URL="ws://127.0.0.1:$port"
go test -race -count=1 ./internal/signaling ./internal/signalserver
go test -race -count=1 -run TestWorker ./test
