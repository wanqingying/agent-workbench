#!/bin/bash
set -eu
umask 077
cd "${MEMORY_SERVICE_ROOT:-/workspace/personal-knowledge-memory}"
[[ -x bin/memory-service ]] || { echo "缺少可执行文件 $PWD/bin/memory-service" >&2; exit 1; }
exec 9>"${XDG_DATA_HOME:?}/memory-supervisor.lock"
flock -n 9 || exit 0
export MEMORY_PROJECT_DIR="$PWD"
# Let the service resolve its own environment, optional .env and defaults.
set -o pipefail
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
    # Read the effective endpoint again after a config change on restart.
    url=$(./bin/memory-service plugin-config |
        python3 -c 'import json,sys; print(json.load(sys.stdin)["serviceURL"])' 2>/dev/null) || {
        echo "$(date -Is) memory-service plugin-config failed; cannot check readiness" >&2
        url=
    }
    ./bin/memory-service serve &
    child=$!
    ready=0
    while [[ -n "$url" ]] && (( SECONDS - started < 30 )) && kill -0 "$child" 2>/dev/null; do
        if curl --noproxy '*' -fs --max-time 2 "${url%/}/health" |
            python3 -c 'import json,sys; r=json.load(sys.stdin); sys.exit(r.get("status")!="ok" or r.get("service")!="personal-knowledge-memory")' 2>/dev/null; then
            ready=1
            break
        fi
        sleep 1
    done
    echo "$(date -Is) memory-service pid=$child ready=$ready"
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
