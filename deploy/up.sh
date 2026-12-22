#!/usr/bin/env bash
set -euo pipefail
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# 本机私有变量（可选）；.env.local 已被 .gitignore 忽略
if [ -f "$DIR/.env.local" ]; then
  set -a
  . "$DIR/.env.local"
  set +a
fi
docker compose \
  -f /opt/workbuddy2api/docker-compose.yml \
  -f "$DIR/docker-compose.hook.yml" \
  up -d --pull never "$@"
