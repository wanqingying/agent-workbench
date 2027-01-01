#!/bin/bash
set -eu
umask 077
root=${MEMORY_SERVICE_ROOT:-}
if [[ -z "$root" ]]; then
    root=${WORKSPACE_ROOT:-/workspace}/personal-knowledge-memory
    if [[ ! -d "$root" ]]; then
        root=$(python3 - "${XDG_CONFIG_HOME:-$HOME/.config}/agent-environment.json" <<'PY'
import json, sys
from pathlib import Path

manifest = Path(sys.argv[1])
checkout = json.loads(manifest.read_text()).get('source', {}).get('checkout') if manifest.is_file() else None
if not checkout or not Path(checkout).is_absolute():
    sys.exit('无法定位本机检出目录，请设置 MEMORY_SERVICE_ROOT 指向 GoCat 目录')
print((Path(checkout) / 'gocat').resolve(strict=True))
PY
        )
    fi
fi
cd -P -- "$root"
# Keep existing volumes on their installed service until explicitly switched.
if [[ -x bin/gocat ]]; then
    memory=(./bin/gocat memory)
elif [[ -x bin/memory-service ]]; then
    memory=(./bin/memory-service)
else
    echo "缺少可执行文件 $PWD/bin/gocat 或 bin/memory-service" >&2
    exit 1
fi
exec 9>"${XDG_DATA_HOME:?}/memory-supervisor.lock"
flock -n 9 || exit 0
export MEMORY_PROJECT_DIR="${MEMORY_PROJECT_DIR:-$PWD}"
# Keep the manager projects with GoCat even when the configuration still
# lives in the legacy checkout. Explicit environment and .env settings win.
if [[ -x bin/gocat && -z ${MEMORY_OPENCODE_WORKDIR:-} ]] &&
   ! grep -Eq '^[[:space:]]*(export[[:space:]]+)?MEMORY_OPENCODE_WORKDIR[[:space:]]*=' "$MEMORY_PROJECT_DIR/.env" 2>/dev/null; then
    export MEMORY_OPENCODE_WORKDIR="$PWD/.memory-opencode"
fi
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
    url=$("${memory[@]}" plugin-config |
        python3 -c 'import json,sys; print(json.load(sys.stdin)["serviceURL"])' 2>/dev/null) || {
        echo "$(date -Is) memory-service plugin-config failed; cannot check readiness" >&2
        url=
    }
    "${memory[@]}" serve &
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
