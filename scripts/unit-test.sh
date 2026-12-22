#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

for command_name in go npm; do
  if ! command -v "$command_name" >/dev/null 2>&1; then
    echo "$command_name is required to run the unit tests." >&2
    exit 1
  fi
done

echo "Installing frontend dependencies..."
npm --prefix "$PROJECT_ROOT/web" install

echo "Running frontend checks..."
npm --prefix "$PROJECT_ROOT/web" run check

echo "Running backend tests..."
(cd "$PROJECT_ROOT" && go test ./...)

echo "Unit tests completed successfully."
