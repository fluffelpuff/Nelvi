[English](OPERATIONS.md) · [Deutsch](OPERATIONS.de.md) · **简体中文**

# Nelvi 1.0.0 – 运维与故障诊断

以下命令使用受管的主机管理器。

## 检查运行中的技术栈

```sh
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance demo --json
```

受管实例包含 `nelvi-core`、`nelvi-file-service` 和 `nelvi-frontend`。它们的日志和健康状态属于经过验证的内部引擎，而不是外部的 Docker Engine。

此外，还应测试实际的健康检查端点和功能；`/health/ready` 由 Core 提供，但该端点是否可达取决于网络和代理配置。仅有进程在运行，并不代表数据库、Redis 或对象访问工作正常。

## 常见故障模式

| 故障现象 | 首先检查 | 下一步 |
| --- | --- | --- |
| 前端构建失败 | `nelvi-frontend` 构建中确切的出错行、缺失的源文件或 npm 依赖 | 修复真正的前端 Docker 构建，不要通过额外的后端 COPY 绕过。 |
| 无法登录 | Core 日志、持久化、初始化（bootstrap）配置、浏览器 Origin | 检查管理员和会话上下文。 |
| 应用未显示 | 安装状态、组织分配、应用诊断、用户权限 | 单独检查运行时和目录错误。 |
| 文件传输失败 | File Service 日志、对象存储和 PostgreSQL | 检查服务令牌、存储桶、访问凭据和网络。 |
| CPU 负载过高 | Core、Redis 和指标代理（metrics agent）的日志以及容器资源 | 先进行测量并确定可复现的负载情况，再进行优化。 |

## 数据存储

实例包含用于 PostgreSQL、Redis、对象存储、Nelvi 数据和软件包集（bundles）的持久化卷。不得将删除容器和数据卷作为例行修复手段。

备份时请使用受支持的备份格式 `.nelvi-backup`，并将备份文件另外保存在受影响的 Docker 卷之外。恢复时需要停止 Core 实例。参见[备份与恢复](BACKUP-RESTORE.zh-CN.md)。

## 安全地发布变更

更换版本之前：检查数据和密钥备份，记录镜像和配置状态，选择维护窗口，测试新的技术栈，并验证重新启动以及关键的应用流程。[发布审批](RELEASE.zh-CN.md)中的测试不能被单纯的 Docker 构建成功所替代。

## 检查 Workspace 会话

中断的连接不得永久阻塞某个 Workspace。如果 120 秒内没有成功续约，租约将失效。Core 在启动时以及之后定期将孤立的会话设为 `SUSPENDED`。窗口状态自最后一次更新起最多可恢复 24 小时。之后，维护任务会删除会话、提供方状态和变更历史。身份认证与此分开管理。

如果某个会话看起来被锁定，请先检查原来的浏览器客户端是否仍然可达。如果不可达，请等到租约结束，重新加载登录页面并再次获取恢复选项。自动清理的错误会在 Core 日志中以 `workspace.lifecycle_cleanup_failed` 记录。指标 `nelvi_workspace_lifecycle_total` 统计转为 `SUSPENDED` 的次数以及被删除的会话。

## 扩展性与负载检查

组织列表使用一个**绑定于单次请求的层级索引**。它只计算一次可达的下级组织和排序键，而不是反复完整遍历组织树。该索引**不存储任何用户权限**，也不会跨请求保留；因此，组织归属的变更无需缓存失效即可在下一次请求时生效。被锁定或未分配的组织仍按现有的 Core 规则处理。

可以使用 Go 在同一台机器上以可复现的方式测量查询路径：

```sh
go test -C src/backend ./internal/store -run '^TestOrganizationIndex' -count=1
go test -C src/backend ./internal/store -run '^$' -bench '^BenchmarkOrganizationList$' -benchtime=100ms -count=1
```

这些基准测试使用合成的组织层级；其运行时间**并不能**说明完整的用户登录、HTTP 延迟或真实的租户负载。

对于已在本地启动的 Nelvi 技术栈，可以运行一个**有限的、只在 `127.0.0.1` 上工作的** HTTP 和 WebSocket 测试：

```sh
python3 src/tools/measure-compose-load.py --port 18080 --http-requests 160 --ws-connections 24 --concurrency 8 --report compose-load-report.json
```

在隔离的 CI 中，内部 Docker 探测适配器还会额外采集一次*单独的* `docker stats` 快照。没有该适配器时，请勿使用 `--project`。JSON 输出记录了成功探测的数量、错误率、吞吐量以及 p50/p95/p99。一旦某个 HTTP 请求或 WebSocket 升级失败，进程将以退出码 1 结束。HTTP 探测只请求首页，WebSocket 探测检查升级握手；经过身份认证的用户操作、长时间运行的 WebSocket 会话、数据库吞吐量和真实的 NAPP 启动**不**属于这一小型负载测试。一次成功的运行并不是容量认证。

在 CI 流水线中，同样的有限检查会在 Compose 实际启动后运行。即使出现故障，报告也会作为制品（artifacts）保留。生产环境的容量规划需要更长时间、单独批准的多用户场景以及对 PostgreSQL 和 Redis 负载的测量。
