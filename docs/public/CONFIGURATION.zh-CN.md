[English](CONFIGURATION.md) · [Deutsch](CONFIGURATION.de.md) · **简体中文**

# Nelvi 1.0.0 – 配置

Nelvi 读取环境变量。`.env.example` 是一个**开发示例**，并非适用于公开实例的安全默认配置。`compose.yml` 中还有额外的开发用回退值；`docker/compose.production.yml` 要求为重要的密钥提供显式值。

## 重要变量与职责

| 领域 | 变量 | 说明 |
| --- | --- | --- |
| 公开访问 | `NELVI_HTTP_PORT`、`NELVI_SERVER_URL`、`NELVI_PUBLIC_ORIGIN` | 服务器 URL 和 Origin 的配置须与外部端点保持一致。 |
| PostgreSQL | `NELVI_POSTGRES_PASSWORD`、`NELVI_POSTGRES_DSN`、`NELVI_PERSISTENCE_BACKEND` | 不要将访问凭据存放在版本控制中。 |
| Redis | `NELVI_REDIS_URL`、`NELVI_EVENT_BUS_BACKEND`、`NELVI_JOB_QUEUE_BACKEND`、`NELVI_LOCK_BACKEND` | Redis 用于事件和任务处理，不能作为唯一的备份来源。 |
| S3 对象存储 | `NELVI_S3_ENDPOINT`、`NELVI_S3_BUCKET`、`NELVI_S3_ACCESS_KEY`、`NELVI_S3_SECRET_KEY`、`NELVI_BLOB_BACKEND` | 确保 Blob 访问和卷（volume）持久化。 |
| Core 与服务认证 | `NELVI_SERVICE_TOKEN`、`NELVI_SERVICE_TOKEN_FILE` | 内部令牌，切勿分发给客户端。随附的 Compose 文件直接使用该值。 |
| 密钥（Secrets） | `NELVI_SECRETS_MASTER_KEY`、`NELVI_SECRETS_MASTER_KEY_FILE` | 该密钥必须单独且可恢复地保管；值为空时密钥功能将被锁定。 |
| 首次设置 | `NELVI_BOOTSTRAP_USER`、`NELVI_BOOTSTRAP_PASSWORD`、`NELVI_BOOTSTRAP_PASSWORD_FILE` | 仅在有意进行无人值守的首次设置时设置。 |
| 浏览器安全 | `NELVI_WS_ALLOWED_ORIGINS`、`NELVI_WS_ALLOW_MISSING_ORIGIN` | 显式限制 Origin；仅在有意为之时才允许缺失 Origin。 |
| 指标 | `NELVI_METRICS_ENABLED`、`NELVI_METRICS_TOKEN` | 单独保护监控访问。 |
| 受管应用 | `NELVI_MANAGED_ARTIFACTS`、`NELVI_NAR_STORE_DIR` | 由部署管理的软件包适用单独的管理规则。 |
| 备份 | `NELVI_BACKUP_DIR`、`NELVI_SAFE_MODE`、`NELVI_RECOVERY_MODE` | 恢复是一项离线操作。 |
| Workspace 会话 | `NELVI_WS_HEARTBEAT_INTERVAL`、`NELVI_WS_HEARTBEAT_TIMEOUT`、`NELVI_WORKSPACE_LEASE_TTL`、`NELVI_WORKSPACE_LEASE_RENEW_BEFORE`、`NELVI_WORKSPACE_RECOVERY_RETENTION` | 默认值：心跳 30 秒，WebSocket 超时 90 秒，租约 120 秒，恢复数据保留 24 小时。 |

## 检查受管实例

```sh
./nelvi.sh runtime audit --instance ID --json
```

Compose 文件是内部运行时约定。不得直接部署到主机引擎上。不要将配置和访问凭据复制到公开日志或工单中。

## 更换密码与密钥

请在所有受影响的服务中协调一致地更换访问凭据。**不要**随意更换 Secrets-Master-Key 的密钥材料：已加密的密钥绑定在原有的主密钥上。在进行更改之前，应准备好备份、恢复测试以及有记录的回退方案。

参见[安全](SECURITY.zh-CN.md)、[备份与恢复](BACKUP-RESTORE.zh-CN.md)和[运维](OPERATIONS.zh-CN.md)。

## Workspace 会话的生命周期

Workspace 与登录会话是不同的对象。Nelvi 在服务器端使用有时限的 Workspace 锁（租约，lease）。默认情况下，WebSocket 心跳每 30 秒发送一次；如果没有收到后续的心跳确认，Workspace 租约将在**最后一次成功续约后 120 秒**结束。短暂的中断可以在仍然有效的租约内得到衔接，而不会更换所有者。租约到期后，其他客户端可以接管该会话；此时会分配新的租约代次，旧客户端将无法再写入恢复相关的更改。

Core 在启动时以及正常运行期间每 30 秒执行一次维护。它会把已过期的活动会话设为 `SUSPENDED`，并删除在 **24 小时内未更新**且不再被持有的恢复点，包括相关的提供方（provider）数据。仍然有效的租约不会被删除。恢复列表甚至会在下一次维护运行之前就隐藏过旧的条目。

可以通过上述环境变量以 Go 时长格式（`30s`、`2m`、`24h`）调整默认值。每次确认的心跳都会将服务器端租约再延长 120 秒。因此，时限从最后一次**成功的心跳**开始计算，而不是从用户最后一次可见的点击开始计算。修改保留时长时，应与数据保护和备份要求相协调。备份中仍可能包含较旧的恢复信息。

**连接行为。** Workspace 将来自 Core 的每条消息都视为存活信号。如果连接静默的时间超过心跳时限（例如在休眠或网络切换之后），客户端会自行断开并重新连接。当网络恢复或标签页重新可见时，它会立即进行检查，而不是继续等待。新连接遵循 0.5 到 15 秒、带随机成分的指数退避。连接中断时，未完成的请求会以可重试的错误失败，且不会自动重发。Core 期望在连接建立后 15 秒内收到 `hello`。关闭时，它不再接受新的 WebSocket 连接（HTTP 503），并以代码 1001 关闭现有连接，以便客户端立即重新连接。
