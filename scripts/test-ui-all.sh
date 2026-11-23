#!/usr/bin/env bash
# Run every browser UI regression script (scripts/test-*.js) and summarize.
# Requires Node.js and Chrome/Chromium (override with BROWSER_BIN).
# Usage: ./scripts/test-ui-all.sh [name-filter]
set -u
cd "$(dirname "$0")/.."
filter="${1:-}"
pass=0
failed=()
for script in scripts/test-*.js; do
  name="$(basename "$script")"
  [[ -n "$filter" && "$name" != *"$filter"* ]] && continue
  log="$(mktemp)"
  if node "$script" >"$log" 2>&1; then
    pass=$((pass + 1))
    echo "PASS $name"
  else
    failed+=("$name")
    echo "FAIL $name"
    tail -n 15 "$log" | sed 's/^/    /'
  fi
  rm -f "$log"
done
echo "UI tests: $pass passed, ${#failed[@]} failed"
[[ ${#failed[@]} -eq 0 ]]
