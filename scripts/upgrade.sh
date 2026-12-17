#!/usr/bin/env bash

set -euo pipefail

if [[ $# -ne 3 ]]; then
  printf 'Usage: %s <prepare|copy-config|post-copy|finalize> <current-dir> <target-dir>\n' "$0" >&2
  exit 1
fi

case "$1" in
  prepare|finalize) exit 0 ;;
  post-copy)
    target_dir=$3
    if [[ "${ROUTER_MODE:-cluster}" == gateway ]] ||
      [[ -f "$target_dir/config.gateway.yaml" && ! -f "$target_dir/config.yaml" ]]; then
      printf 'Skipping database migrations for gateway mode.\n'
      exit 0
    fi
    [[ -f "$target_dir/scripts/migrate.sh" ]] || {
      printf 'Migration script not found: %s/scripts/migrate.sh\n' "$target_dir" >&2
      exit 1
    }
    exec bash "$target_dir/scripts/migrate.sh"
    ;;
  copy-config)
    [[ -d "$3" ]] || { printf 'Target directory not found: %s\n' "$3" >&2; exit 1; }
    copied_config=false
    for config_name in config.yaml config.gateway.yaml; do
      if [[ -f "$2/$config_name" ]]; then
        cp -f "$2/$config_name" "$3/$config_name"
        copied_config=true
      fi
    done
    [[ "$copied_config" == true ]] || {
      printf 'No config.yaml or config.gateway.yaml found in %s\n' "$2" >&2
      exit 1
    }
    ;;
  *)
    printf 'Unsupported upgrade phase: %s\n' "$1" >&2
    exit 1
    ;;
esac
