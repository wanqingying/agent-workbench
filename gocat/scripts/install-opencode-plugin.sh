#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CONFIG_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/opencode"
TARGET="$CONFIG_DIR/plugins/personal-knowledge-memory"

cd "$ROOT"
settings="$(go run ./cmd/gocat memory plugin-config)"
mkdir -p "$TARGET" "$CONFIG_DIR/instructions"
printf '%s\n' "$settings" > "$TARGET/settings.json"
cp "$ROOT/../agent/opencode/plugins/personal-knowledge-memory/index.ts" "$TARGET/index.ts"
mkdir -p "$TARGET/admin"
cp "$ROOT/../agent/opencode/plugins/personal-knowledge-memory/admin/SKILL.md" "$TARGET/admin/SKILL.md"
cp "$ROOT/../agent/opencode/instructions/personal-knowledge-memory.md" "$CONFIG_DIR/instructions/personal-knowledge-memory.md"

cat <<EOF
Installed OpenCode tools plugin to:
  $TARGET

Installed instruction snippet to:
  $CONFIG_DIR/instructions/personal-knowledge-memory.md

To make work agents proactively consult the knowledge base, add the instruction
file to the "instructions" array in $CONFIG_DIR/opencode.jsonc, or append it to
your global AGENTS.md if that is how your OpenCode configuration is managed.
Installed connection settings: $settings
Reinstall after changing the data directory or service address.
EOF
