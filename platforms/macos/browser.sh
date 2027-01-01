#!/bin/bash
set -eu
exec open -na "Google Chrome" --args --remote-debugging-address=127.0.0.1 \
  --remote-debugging-port=9222 --user-data-dir="$HOME/Library/Application Support/AgentChrome"
