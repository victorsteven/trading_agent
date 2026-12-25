#!/bin/bash
# Build the bot for the server and install it there.
#   deploy/deploy.sh <server-ip> [path-to-ssh-key]
# It replaces the program and the systemd units. It does not touch the
# settings file /etc/trading_agent/env or the memory database on the server, and
# it does not turn the schedules on or off.
set -euo pipefail
ip=${1:?usage: deploy/deploy.sh <server-ip> [path-to-ssh-key]}
key=${2:-$HOME/.ssh/oanda_bot}
cd "$(dirname "$0")/.."
opts=(-i "$key" -o IdentitiesOnly=yes)

go test ./... >/dev/null
GOOS=linux GOARCH=amd64 go build -trimpath -o bin/trading_agent_linux ./cmd/trading_agent
scp -q "${opts[@]}" bin/trading_agent_linux deploy/trading_agent.service deploy/trading_agent.timer deploy/trading_agent_report.service deploy/trading_agent_report.timer "root@$ip:/tmp/"
ssh "${opts[@]}" "root@$ip" 'set -e
install -m 755 /tmp/trading_agent_linux /usr/local/bin/trading_agent
install -m 644 /tmp/trading_agent.service /tmp/trading_agent.timer /tmp/trading_agent_report.service /tmp/trading_agent_report.timer /etc/systemd/system/
rm /tmp/trading_agent_linux /tmp/trading_agent.service /tmp/trading_agent.timer /tmp/trading_agent_report.service /tmp/trading_agent_report.timer
systemctl daemon-reload
echo "installed: $(sha256sum /usr/local/bin/trading_agent | cut -c1-12)"
echo "agent schedule: $(systemctl is-enabled trading_agent.timer 2>/dev/null || true)"
echo "daily email schedule: $(systemctl is-enabled trading_agent_report.timer 2>/dev/null || true)"'
