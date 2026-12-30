#!/bin/bash
set -eu
umask 077
cd "${MEMORY_SERVICE_ROOT:-/workspace/personal-knowledge-memory}"
[[ -x bin/memory-service && -f .env ]] || { echo "缺少知识服务二进制或 .env"; exit 1; }
exec 9>"${XDG_DATA_HOME:?}/memory-supervisor.lock"
flock -n 9 || exit 0
export MEMORY_PROJECT_DIR="$PWD"
export MEMORY_LOG_CONSOLE=false
export OPENCODE_URL="${OPENCODE_URL:-http://127.0.0.1:${OPENCODE_PORT:-4096}}"
child=
stop() {
    trap - TERM INT
    if [[ -n "$child" ]]; then
        kill -TERM "$child" 2>/dev/null || true
        wait "$child" || true
    fi
    exit 0
}
trap stop TERM INT
delay=5
while true; do
    started=$SECONDS
    ./bin/memory-service serve &
    child=$!
    status=0
    wait "$child" || status=$?
    child=
    if (( SECONDS - started >= 300 )); then delay=5; fi
    echo "$(date -Is) memory-service exit=$status retry=${delay}s"
    sleep "$delay" &
    child=$!
    wait "$child"
    child=
    if (( delay < 150 )); then delay=$((delay*2)); else delay=300; fi
done
