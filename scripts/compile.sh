#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

for command_name in go npm; do
  if ! command -v "$command_name" >/dev/null 2>&1; then
    echo "$command_name is required to compile the project." >&2
    exit 1
  fi
done

echo "Installing frontend dependencies..."
(cd "$PROJECT_ROOT/web" && npm install)

echo "Building frontend..."
(cd "$PROJECT_ROOT/web" && npm run build)

echo "Building backend..."
mkdir -p "$PROJECT_ROOT/build"
(cd "$PROJECT_ROOT" && go build -o build/router ./cmd/router)

echo "Compilation completed successfully."
