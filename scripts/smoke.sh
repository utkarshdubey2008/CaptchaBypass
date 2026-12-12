#!/usr/bin/env bash
# Smoke test against a running instance. Usage:
#   BASE=http://127.0.0.1:8077 KEY=secret ./scripts/smoke.sh
set -euo pipefail

BASE="${BASE:-http://127.0.0.1:8077}"
KEY="${KEY:-}"

auth=()
[[ -n "$KEY" ]] && auth=(-H "X-Api-Key: $KEY")

check() {
  local name="$1" path="$2" want="$3"
  local code
  code=$(curl -s -o /dev/null -w '%{http_code}' "${auth[@]}" "$BASE$path")
  if [[ "$code" == "$want" ]]; then
    printf '  %-22s %s\n' "$name" "$code"
  else
    printf '  %-22s %s (want %s)\n' "$name" "$code" "$want" >&2
    exit 1
  fi
}

echo "smoke: $BASE"
check healthz /healthz 200
check docs /docs 200
check landing / 200
check health /health "$([[ -n "$KEY" ]] && echo 200 || echo 401)"
check stats /stats "$([[ -n "$KEY" ]] && echo 200 || echo 401)"
check unknown /nope 404
echo "ok"
