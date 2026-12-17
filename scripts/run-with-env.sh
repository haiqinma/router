#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "Usage: $0 <environment-file> <command> [arguments...]" >&2
  echo "       $0 --validate <environment-file>" >&2
  exit 2
}

validate_gateway_environment() {
  [[ -n "${ROUTER_GATEWAY_SHARED_TOKEN:-}" ]] || { echo "ROUTER_GATEWAY_SHARED_TOKEN is missing from Gateway environment file." >&2; return 1; }
  [[ ${#ROUTER_GATEWAY_SHARED_TOKEN} -ge 32 ]] || { echo "ROUTER_GATEWAY_SHARED_TOKEN must contain at least 32 bytes." >&2; return 1; }
  if [[ -z "${ROUTER_GATEWAY_UPSTREAM_API_KEY:-}${ROUTER_GATEWAY_OPENAI_API_KEY:-}${ROUTER_GATEWAY_GEMINI_API_KEY:-}" ]]; then
    echo "At least one of ROUTER_GATEWAY_UPSTREAM_API_KEY, ROUTER_GATEWAY_OPENAI_API_KEY, or ROUTER_GATEWAY_GEMINI_API_KEY is required." >&2
    return 1
  fi
  local upstream_key
  for upstream_key in "${ROUTER_GATEWAY_UPSTREAM_API_KEY:-}" "${ROUTER_GATEWAY_OPENAI_API_KEY:-}" "${ROUTER_GATEWAY_GEMINI_API_KEY:-}"; do
    [[ -z "$upstream_key" || "$ROUTER_GATEWAY_SHARED_TOKEN" != "$upstream_key" ]] || { echo "Gateway shared token must differ from every upstream API key." >&2; return 1; }
  done
}

load_gateway_environment() {
  local environment_file="$1"
  local line key value first last line_number=0
  [[ -f "$environment_file" ]] || { echo "Gateway environment file not found: $environment_file" >&2; return 1; }
  unset ROUTER_GATEWAY_SHARED_TOKEN ROUTER_GATEWAY_UPSTREAM_API_KEY ROUTER_GATEWAY_OPENAI_API_KEY ROUTER_GATEWAY_GEMINI_API_KEY
  while IFS= read -r line || [[ -n "$line" ]]; do
    line_number=$((line_number + 1))
    line="${line%$'\r'}"
    line="${line#"${line%%[![:space:]]*}"}"
    [[ -z "$line" || "$line" == \#* ]] && continue
    if [[ "$line" == export\ * ]]; then line="${line#export }"; fi
    [[ "$line" == *=* ]] || { echo "Invalid Gateway environment entry at line $line_number." >&2; return 1; }
    key="${line%%=*}"
    value="${line#*=}"
    case "$key" in
      ROUTER_GATEWAY_SHARED_TOKEN|ROUTER_GATEWAY_UPSTREAM_API_KEY|ROUTER_GATEWAY_OPENAI_API_KEY|ROUTER_GATEWAY_GEMINI_API_KEY) ;;
      *) echo "Unsupported variable in Gateway environment file at line $line_number." >&2; return 1 ;;
    esac
    if [[ ${#value} -ge 2 ]]; then
      first="${value:0:1}"
      last="${value: -1}"
      if [[ ("$first" == '"' && "$last" == '"') || ("$first" == "'" && "$last" == "'") ]]; then
        value="${value:1:${#value}-2}"
      elif [[ "$first" == '"' || "$first" == "'" || "$last" == '"' || "$last" == "'" ]]; then
        echo "Unbalanced quote in Gateway environment file at line $line_number." >&2
        return 1
      fi
    elif [[ "$value" == '"' || "$value" == "'" ]]; then
      echo "Unbalanced quote in Gateway environment file at line $line_number." >&2
      return 1
    fi
    export "$key=$value"
  done < "$environment_file"
  validate_gateway_environment
}

if [[ "${1:-}" == --validate ]]; then
  [[ $# -eq 2 ]] || usage
  load_gateway_environment "$2"
  echo "Gateway environment file is valid."
  exit 0
fi

[[ $# -ge 2 ]] || usage
environment_file="$1"
shift
load_gateway_environment "$environment_file"
exec "$@"
