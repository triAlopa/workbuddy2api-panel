# deploy：workbuddy2api 签到积分通知

签到积分通知已编入源码（`internal/scheduler/checkin_notify.go`，提交 `1499145`），不是 sidecar。
此目录只放服务器部署文件。

## 文件

- `docker-compose.hook.yml`：覆盖镜像和环境变量（`WB2A_CHECKIN_NTFY_URL` 由环境变量提供）
- `.env.local`：本机私有配置，已被 `.gitignore` 忽略；内容示例：
  ```
  WB2A_CHECKIN_NTFY_URL=https://ntfy.sh/你的topic
  ```
- `Dockerfile.hook`：从基础镜像派生，替换 `/app/wb2api`
- `up.sh`：加载 `.env.local`，使用 `/opt/workbuddy2api/docker-compose.yml` + 本目录覆盖文件启动容器

## 当前配置

- 本地镜像：`workbuddy2api-panel:checkin-hook`
- 基底：`ghcr.io/misakano7545/workbuddy2api-panel:latest`（源码版本 `2026.12.20.914`）
- 行为：签到/补签触发后延迟 10 分钟，先刷新每个账号余额再推送；10 分钟内重复触发只发最后一条
- 内存软上限：`GOMEMLIMIT=128MiB`

## 管理

```bash
# 重建/重启容器（不要在 /opt/workbuddy2api 里直接 docker compose up）
bash /home/deploy/projects/trialopa/workbuddy2api-panel/deploy/up.sh

# 看日志
docker logs -f workbuddy2api 2>&1 | grep -aE 'checkin|checkin-notify'

# 只重启
docker restart workbuddy2api
```

`WB2A_CHECKIN_NTFY_URL` 为空时不推送；改延迟就改 `WB2A_CHECKIN_NOTIFY_DELAY`（如 `5m`），再跑 `up.sh`。

## 重建镜像

```bash
cd /home/deploy/projects/trialopa/workbuddy2api-panel
mkdir -p /tmp/wb2api-build
GOCACHE=/tmp/gocache GOMODCACHE=/tmp/gomodcache GOPROXY=https://goproxy.cn,direct CGO_ENABLED=0 \
go build -trimpath -ldflags="-s -w -X main.appVersion=<VERSION>" \
  -o /tmp/wb2api-build/wb2api ./cmd/server
cp deploy/Dockerfile.hook /tmp/wb2api-build/Dockerfile
docker build --pull=false -t workbuddy2api-panel:checkin-hook /tmp/wb2api-build
bash deploy/up.sh
```
