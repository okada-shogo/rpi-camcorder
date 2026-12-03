#!/usr/bin/env bash
set -euo pipefail
HOST="${1:?usage: scripts/deploy.sh user@host}"
cd "$(dirname "$0")/.."
[ -x camcorder ] || scripts/build.sh
ssh "$HOST" 'sudo systemctl stop recorder-ui 2>/dev/null || true'
scp camcorder "$HOST":/tmp/camcorder
ssh "$HOST" 'sudo install -m0755 /tmp/camcorder /opt/camcorder/camcorder && sudo systemctl start recorder-ui && sleep 1 && systemctl is-active recorder-ui'
