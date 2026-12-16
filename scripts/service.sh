#!/usr/bin/env bash
set -euo pipefail

command_name="${1:-status}"
root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
binary_path="${ROUTER_BINARY:-$root_dir/build/router}"
mode="${ROUTER_MODE:-cluster}"
port="${ROUTER_PORT:-3011}"
# The Gateway binary resolves its own YAML port unless explicitly overridden.
if [[ "$mode" == gateway ]]; then port="${ROUTER_PORT:-}"; fi
default_config="config.yaml"
if [[ "$mode" == gateway ]]; then default_config="config.gateway.yaml"; fi
config_path="${ROUTER_CONFIG:-$root_dir/$default_config}"
env_file="${ROUTER_ENV_FILE:-}"
case "$mode" in
  cluster)
    default_service_name="yeying-router-localhost"
    default_log_dir="$root_dir/logs"
    ;;
  api|worker|gateway)
    default_service_name="yeying-router-$mode-localhost"
    default_log_dir="$root_dir/logs/$mode"
    ;;
  *)
    default_service_name="yeying-router-localhost"
    default_log_dir="$root_dir/logs"
    ;;
esac
service_name="${ROUTER_SERVICE_NAME:-$default_service_name}"
log_dir="${ROUTER_LOG_DIR:-$default_log_dir}"

die() {
  echo "Error: $*" >&2
  exit 1
}

require_binary() {
  [[ -x "$binary_path" ]] || die "Router binary not found or not executable: $binary_path. Build with: go build -o build/router ./cmd/router"
}

require_command() {
  command -v "$1" >/dev/null 2>&1 || die "Required command not found: $1"
}

require_safe_service_name() {
  [[ "$service_name" =~ ^[A-Za-z0-9._-]+$ ]] || die "ROUTER_SERVICE_NAME contains unsupported characters: $service_name"
}

validate_environment_file() {
  if [[ "$mode" == gateway && -z "$env_file" ]]; then
    die "ROUTER_MODE=gateway requires ROUTER_ENV_FILE with the Gateway credentials."
  fi
  if [[ "$mode" != gateway && -n "$env_file" ]]; then
    die "ROUTER_ENV_FILE is supported only in gateway mode."
  fi
  if [[ -n "$env_file" ]]; then
    [[ "$env_file" == /* ]] || die "ROUTER_ENV_FILE must be an absolute path."
    [[ "$env_file" != *$'\n'* ]] || die "ROUTER_ENV_FILE must not contain newlines."
    [[ -f "$env_file" ]] || die "ROUTER_ENV_FILE does not exist: $env_file"
    [[ -f "$root_dir/scripts/run-with-env.sh" ]] || die "Gateway environment loader is missing: $root_dir/scripts/run-with-env.sh"
    bash "$root_dir/scripts/run-with-env.sh" --validate "$env_file" >/dev/null || die "ROUTER_ENV_FILE is invalid."
  fi
}

xml_escape() {
  printf '%s' "$1" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'
}

systemd_quote() {
  local value="$1"
  value="${value//\\/\\\\}"
  value="${value//\"/\\\"}"
  value="${value//%/%%}"
  printf '"%s"' "$value"
}

run_privileged() {
  if [[ "$(id -u)" -eq 0 ]]; then
    "$@"
  else
    sudo "$@"
  fi
}

launch_agent_path="$HOME/Library/LaunchAgents/$service_name.plist"
systemd_unit_path="/etc/systemd/system/$service_name.service"

macos_plist() {
  local launch_binary="$binary_path"
  local launch_args="" port_args=""
  if [[ -n "$port" ]]; then
    port_args="    <string>--port</string>
    <string>$(xml_escape "$port")</string>"
  fi
  local environment_file_xml binary_path_xml env_loader_xml
  environment_file_xml="$(xml_escape "$env_file")"
  binary_path_xml="$(xml_escape "$binary_path")"
  env_loader_xml="$(xml_escape "$root_dir/scripts/run-with-env.sh")"
  if [[ -n "$env_file" ]]; then
    launch_binary="/bin/bash"
    launch_args="    <string>$env_loader_xml</string>
    <string>$environment_file_xml</string>
    <string>$binary_path_xml</string>"
  fi
  cat <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>$(xml_escape "$service_name")</string>
  <key>ProgramArguments</key>
  <array>
    <string>$(xml_escape "$launch_binary")</string>
$launch_args
    <string>--mode</string>
    <string>$(xml_escape "$mode")</string>
    <string>--config</string>
    <string>$(xml_escape "$config_path")</string>
$port_args
    <string>--log-dir</string>
    <string>$(xml_escape "$log_dir")</string>
  </array>
  <key>WorkingDirectory</key>
  <string>$(xml_escape "$root_dir")</string>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>$(xml_escape "$log_dir/service.stdout.log")</string>
  <key>StandardErrorPath</key>
  <string>$(xml_escape "$log_dir/service.stderr.log")</string>
</dict>
</plist>
EOF
}

linux_unit() {
  local user_name port_args="" launcher
  if [[ -n "$port" ]]; then port_args=" --port $(systemd_quote "$port")"; fi
  launcher="$(systemd_quote "$binary_path")"
  if [[ -n "$env_file" ]]; then
    launcher="/bin/bash $(systemd_quote "$root_dir/scripts/run-with-env.sh") $(systemd_quote "$env_file") $launcher"
  fi
  user_name="${ROUTER_SERVICE_USER:-$(id -un)}"
  cat <<EOF
[Unit]
Description=Router service
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$user_name
WorkingDirectory=$(systemd_quote "$root_dir")
ExecStart=$launcher --mode $(systemd_quote "$mode") --config $(systemd_quote "$config_path")$port_args --log-dir $(systemd_quote "$log_dir")
Restart=always
RestartSec=5
Environment=ROUTER_MODE=$(systemd_quote "$mode")
Environment=ROUTER_PORT=$(systemd_quote "$port")
Environment=ROUTER_LOG_DIR=$(systemd_quote "$log_dir")

[Install]
WantedBy=multi-user.target
EOF
}

macos_install() {
  require_command launchctl
  validate_environment_file
  [[ -f "$config_path" ]] || die "Router config not found: $config_path"
  require_binary
  mkdir -p "$HOME/Library/LaunchAgents" "$log_dir"
  launchctl bootout "gui/$(id -u)/$service_name" >/dev/null 2>&1 || true
  macos_plist > "$launch_agent_path"
  launchctl bootstrap "gui/$(id -u)" "$launch_agent_path"
  launchctl enable "gui/$(id -u)/$service_name" >/dev/null 2>&1 || true
  echo "Installed and started $service_name ($launch_agent_path)."
}

macos_uninstall() {
  require_command launchctl
  launchctl bootout "gui/$(id -u)/$service_name" >/dev/null 2>&1 || true
  launchctl disable "gui/$(id -u)/$service_name" >/dev/null 2>&1 || true
  rm -f "$launch_agent_path"
  echo "Uninstalled $service_name."
}

macos_start() {
  require_command launchctl
  [[ -f "$launch_agent_path" ]] || die "Service is not installed. Run: $0 install"
  if ! launchctl print "gui/$(id -u)/$service_name" >/dev/null 2>&1; then
    launchctl bootstrap "gui/$(id -u)" "$launch_agent_path"
  fi
  launchctl kickstart -k "gui/$(id -u)/$service_name"
  echo "Started $service_name."
}

macos_stop() {
  require_command launchctl
  launchctl bootout "gui/$(id -u)/$service_name" >/dev/null 2>&1 || true
  echo "Stopped $service_name."
}

macos_restart() {
  macos_stop
  macos_start
}

macos_status() {
  require_command launchctl
  launchctl print "gui/$(id -u)/$service_name" 2>/dev/null || {
    echo "$service_name is not loaded."
    return 3
  }
}

linux_install() {
  require_command systemctl
  validate_environment_file
  [[ -f "$config_path" ]] || die "Router config not found: $config_path"
  require_binary
  mkdir -p "$log_dir"
  if [[ "$root_dir" == *$'\n'* || "$binary_path" == *$'\n'* || "$log_dir" == *$'\n'* ]]; then
    die "Paths containing newlines are not supported in a systemd unit."
  fi
  linux_unit | run_privileged tee "$systemd_unit_path" >/dev/null
  run_privileged systemctl daemon-reload
  run_privileged systemctl enable --now "$service_name.service"
  echo "Installed and started $service_name ($systemd_unit_path)."
}

linux_uninstall() {
  require_command systemctl
  run_privileged systemctl disable --now "$service_name.service" >/dev/null 2>&1 || true
  run_privileged rm -f "$systemd_unit_path"
  run_privileged systemctl daemon-reload
  echo "Uninstalled $service_name."
}

linux_start() {
  require_command systemctl
  run_privileged systemctl start "$service_name.service"
  echo "Started $service_name."
}

linux_stop() {
  require_command systemctl
  run_privileged systemctl stop "$service_name.service"
  echo "Stopped $service_name."
}

linux_restart() {
  require_command systemctl
  run_privileged systemctl restart "$service_name.service"
  echo "Restarted $service_name."
}

linux_status() {
  require_command systemctl
  run_privileged systemctl status "$service_name.service" --no-pager
}

require_safe_service_name
case "$mode" in
  cluster|api|worker|gateway) ;;
  *) die "ROUTER_MODE must be one of cluster, api, worker, or gateway." ;;
esac
case "$(uname -s)" in
  Darwin)
    case "$command_name" in
      install) macos_install ;;
      uninstall) macos_uninstall ;;
      start) macos_start ;;
      stop) macos_stop ;;
      restart) macos_restart ;;
      status) macos_status ;;
      *) die "Usage: $0 {install|uninstall|start|stop|restart|status}" ;;
    esac
    ;;
  Linux)
    case "$command_name" in
      install) linux_install ;;
      uninstall) linux_uninstall ;;
      start) linux_start ;;
      stop) linux_stop ;;
      restart) linux_restart ;;
      status) linux_status ;;
      *) die "Usage: $0 {install|uninstall|start|stop|restart|status}" ;;
    esac
    ;;
  *)
    die "Unsupported OS: $(uname -s). Use scripts/service.ps1 on Windows."
    ;;
esac
