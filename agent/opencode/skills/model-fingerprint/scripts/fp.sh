#!/bin/sh
set -eu
umask 077
home=${XDG_DATA_HOME:-$HOME/.local/share}/model-fingerprint
py=$home/venv/bin/python3
if [ "${1:-}" = setup ]; then
    python3 -m venv --without-pip "$home/venv"
    python3 -m pip --python "$py" install -q --only-binary=:all: lmfpd==0.4.0 'zstandard; python_version < "3.14"'
elif [ ! -x "$py" ]; then
    echo 'Run sh scripts/fp.sh setup first' >&2
    exit 1
fi
export OPENBLAS_NUM_THREADS=1
exec "$py" -I "$(dirname "$0")/fp.py" "$@"
