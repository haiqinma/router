#!/usr/bin/env bash
set -euo pipefail

cmd="${1:-start}"
root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
bin_path="$root_dir/build/router"
pid_dir="$root_dir/run"
mode="${ROUTER_MODE:-cluster}"
port="${ROUTER_PORT:-3011}"
# The Gateway binary resolves its own YAML port unless explicitly overridden.
if [[ "$mode" == gateway ]]; then port="${ROUTER_PORT:-}"; fi
default_config="config.yaml"
if [[ "$mode" == gateway ]]; then default_config="config.gateway.yaml"; fi
config_path="${ROUTER_CONFIG:-$root_dir/$default_config}"
case "$mode" in
  cluster)
    pid_file="$pid_dir/router.pid"
    default_log_dir="$root_dir/logs"
    ;;
  api|worker|gateway)
    pid_file="$pid_dir/router-$mode.pid"
    default_log_dir="$root_dir/logs/$mode"
    ;;
  *)
    pid_file="$pid_dir/router-$mode.pid"
    default_log_dir="$root_dir/logs"
    ;;
esac
log_dir="${ROUTER_LOG_DIR:-$default_log_dir}"
stop_timeout_seconds="${STOP_TIMEOUT_SECONDS:-30}"
force_stop_timeout_seconds="${FORCE_STOP_TIMEOUT_SECONDS:-5}"

ensure_dirs() {
  mkdir -p "$log_dir" "$pid_dir"
  touch "$log_dir/error.log"
}

is_running() {
  if [[ -f "$pid_file" ]]; then
    local pid
    pid="$(cat "$pid_file")"
    if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
      local state
      state="$(ps -p "$pid" -o stat= 2>/dev/null | tr -d '[:space:]')"
      [[ -n "$state" && "${state:0:1}" != "Z" ]] && return 0
    fi
  fi
  return 1
}

validate_stop_timeouts() {
  [[ "$stop_timeout_seconds" =~ ^[0-9]+$ ]] || { echo "STOP_TIMEOUT_SECONDS must be a non-negative integer." >&2; exit 1; }
  [[ "$force_stop_timeout_seconds" =~ ^[0-9]+$ ]] || { echo "FORCE_STOP_TIMEOUT_SECONDS must be a non-negative integer." >&2; exit 1; }
}

start() {
  ensure_dirs
  if [[ ! -x "$bin_path" ]]; then
    echo "Binary not found or not executable: $bin_path" >&2
    echo "Build first: mkdir -p build && go build -o build/router ./cmd/router" >&2
    exit 1
  fi

  if is_running; then
    echo "Router already running (pid $(cat "$pid_file"))."
    return 0
  fi

  cd "$root_dir"
  case "$mode" in
    cluster|api|worker|gateway) ;;
    *)
      echo "ROUTER_MODE must be one of cluster, api, worker, or gateway." >&2
      exit 1
      ;;
  esac
  if [[ "$mode" == gateway ]]; then
    [[ -f "$config_path" ]] || { echo "Gateway config not found: $config_path" >&2; exit 1; }
    [[ -n "${ROUTER_GATEWAY_SHARED_TOKEN:-}" ]] || { echo "ROUTER_GATEWAY_SHARED_TOKEN is required in gateway mode." >&2; exit 1; }
    [[ ${#ROUTER_GATEWAY_SHARED_TOKEN} -ge 32 ]] || { echo "ROUTER_GATEWAY_SHARED_TOKEN must contain at least 32 bytes." >&2; exit 1; }
    if [[ -z "${ROUTER_GATEWAY_UPSTREAM_API_KEY:-}${ROUTER_GATEWAY_OPENAI_API_KEY:-}${ROUTER_GATEWAY_GEMINI_API_KEY:-}" ]]; then
      echo "At least one Gateway provider API key must be set." >&2
      exit 1
    fi
  fi
  local args=(--mode "$mode" --config "$config_path" --log-dir "$log_dir")
  if [[ -n "$port" ]]; then args+=(--port "$port"); fi
  nohup "$bin_path" "${args[@]}" \
    >>"$log_dir/starter.log" 2>&1 &
  local started_pid=$!
  echo "$started_pid" > "$pid_file"
  if [[ "$mode" == worker ]]; then
    echo "Router worker started (pid $(cat "$pid_file"))."
  elif [[ "$mode" == gateway ]]; then
    # Check both readiness and our child. A previous listener could answer
    # /readyz even if this process failed to bind the configured port.
    if ! HEALTH_MODE=gateway HEALTH_BASE_URL= HEALTH_LOG_DIR="$log_dir" \
        bash "$root_dir/scripts/health-check.sh" --config "$config_path" \
          --level readiness --component readiness --wait 3 --timeout 1 --interval 1 --quiet \
          >>"$log_dir/starter.log" 2>&1 || ! is_running; then
      kill -TERM "$started_pid" 2>/dev/null || true
      wait "$started_pid" 2>/dev/null || true
      unlink "$pid_file"
      echo "Router Gateway failed to start. See $log_dir/starter.log" >&2
      return 1
    fi
    echo "Router Gateway ready (pid $started_pid)."
  else
    echo "Router started (pid $(cat "$pid_file")), port $port."
  fi
}

stop() {
  validate_stop_timeouts
  if [[ ! -f "$pid_file" ]]; then
    echo "Router not running (pid file missing)."
    return 0
  fi

  local pid
  pid="$(cat "$pid_file")"
  if [[ -z "$pid" ]] || ! kill -0 "$pid" 2>/dev/null; then
    rm -f "$pid_file"
    echo "Router not running."
    return 0
  fi

  kill -TERM "$pid" 2>/dev/null || true
  local waited=0
  local stop_wait_limit=$((stop_timeout_seconds * 5))
  while is_running; do
    if (( waited >= stop_wait_limit )); then
      break
    fi
    sleep 0.2
    waited=$((waited + 1))
  done

  if is_running; then
    echo "Graceful stop timed out after ${stop_timeout_seconds}s; sending SIGKILL." >&2
    kill -KILL "$pid" 2>/dev/null || true
    waited=0
    while is_running; do
      if (( waited >= force_stop_timeout_seconds * 5 )); then
        echo "Router process $pid did not exit after SIGKILL; refusing to start." >&2
        return 1
      fi
      sleep 0.2
      waited=$((waited + 1))
    done
  fi

  rm -f "$pid_file"
  echo "Router stopped."
}

restart() {
  if ! stop; then
    return 1
  fi
  start
}

case "$cmd" in
  start) start ;;
  stop) stop ;;
  restart) restart ;;
  *)
    echo "Usage: $(basename "$0") {start|stop|restart}" >&2
    exit 1
    ;;
esac
