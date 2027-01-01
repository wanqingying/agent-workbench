#!/bin/bash
set -eu
cd "$(dirname "$0")/../.."
exec python3 agent/runtime/environment.py "${1:-plan}" macos "${@:2}"
