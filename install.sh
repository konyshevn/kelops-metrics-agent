#!/bin/sh
# Install or update kelops-metrics-agent on Linux (systemd).
#
# First install (run from the unpacked distribution directory):
#   sudo ./install.sh --key klp_...                    # --endpoint https://... is optional
#
# Update: download the new distribution, unpack it and run the same script. No arguments needed:
#   sudo ./install.sh
#
# What it does: creates the system user kelops-metrics-agent, puts the binary into /usr/local/bin,
# the systemd unit into /etc/systemd/system, creates the directory for custom metrics /etc/kelops/checks.d
# (owned by root) and, on the first install only, the config /etc/kelops/metrics-agent.yaml
# (mode 640, group kelops-metrics-agent). Then it enables and restarts the service.
# On every run it replaces the binary and the unit and refreshes /etc/kelops/metrics-agent.yaml.example.
# An existing config is never modified.
set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
BINARY="$SCRIPT_DIR/kelops-metrics-agent"
ENDPOINT=""
KEY=""

while [ $# -gt 0 ]; do
  case "$1" in
    --binary)   BINARY="${2:-}"; shift 2 ;;
    --endpoint) ENDPOINT="${2:-}"; shift 2 ;;
    --key)      KEY="${2:-}"; shift 2 ;;
    -h|--help)  sed -n '2,15p' "$0"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

if [ "$(id -u)" -ne 0 ]; then echo "run as root (sudo)" >&2; exit 1; fi
if [ ! -f "$BINARY" ]; then echo "binary not found: $BINARY (use --binary PATH)" >&2; exit 2; fi
if [ ! -f "$SCRIPT_DIR/kelops-metrics-agent.service" ]; then echo "kelops-metrics-agent.service not found next to install.sh" >&2; exit 2; fi
if ! command -v systemctl >/dev/null 2>&1; then echo "systemd is required" >&2; exit 1; fi

CONFIG=/etc/kelops/metrics-agent.yaml

# Fail before changing anything if a first install has no key.
if [ ! -f "$CONFIG" ] && [ -z "$KEY" ]; then
  echo "first install: --key is required" >&2; exit 2
fi

id -u kelops-metrics-agent >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin kelops-metrics-agent

# Stop a running agent first so the binary can be replaced during an update.
systemctl stop kelops-metrics-agent >/dev/null 2>&1 || true

install -m 0755 "$BINARY" /usr/local/bin/kelops-metrics-agent
install -d -m 0755 -o root -g root /etc/kelops
install -d -m 0755 -o root -g root /etc/kelops/checks.d
install -m 0644 "$SCRIPT_DIR/kelops-metrics-agent.service" /etc/systemd/system/kelops-metrics-agent.service
if [ -f "$SCRIPT_DIR/config.example.yaml" ]; then
  install -m 0644 "$SCRIPT_DIR/config.example.yaml" "$CONFIG.example"
fi

if [ ! -f "$CONFIG" ]; then
  umask 027
  {
    echo "api_key: \"$KEY\""
    if [ -n "$ENDPOINT" ]; then echo "endpoint: \"$ENDPOINT\""; fi
    echo "checks:"
    echo "  dir: /etc/kelops/checks.d"
  } > "$CONFIG"
  chown root:kelops-metrics-agent "$CONFIG"
  chmod 0640 "$CONFIG"
  echo "config created: $CONFIG"
else
  echo "config left unchanged: $CONFIG (new options are described in $CONFIG.example)"
fi

systemctl daemon-reload
systemctl enable kelops-metrics-agent >/dev/null
systemctl restart kelops-metrics-agent

echo "kelops-metrics-agent $(/usr/local/bin/kelops-metrics-agent --version | sed 's/^kelops-metrics-agent //') is installed and running."
echo "  logs:       journalctl -u kelops-metrics-agent -f"
echo "  preview:    sudo -u kelops-metrics-agent /usr/local/bin/kelops-metrics-agent --dry-run"
echo "  own checks: drop an executable script into /etc/kelops/checks.d (owner root, no write for others)"
