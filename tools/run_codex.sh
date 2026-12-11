#!/bin/zsh
set -euo pipefail

ENV_FILE="/Users/terwin/Documents/DatsGame/.env.openai"
if [[ -f "$ENV_FILE" ]]; then
  KEY=$(grep -E '^OPENAI_API_KEY=' "$ENV_FILE" | head -n1 | cut -d= -f2- | tr -d '\r\n"'\'' ')
  if [[ -n "$KEY" ]]; then
    export OPENAI_API_KEY="$KEY"
    export CODEX_API_KEY="$KEY"
  fi
fi

exec /Users/terwin/.local/bin/codex "$@"
