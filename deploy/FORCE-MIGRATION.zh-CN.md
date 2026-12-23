[English](FORCE-MIGRATION.md) · [Deutsch](FORCE-MIGRATION.de.md) · **简体中文**

# 一次性 FORCE 转换（仅限开发）

启动 `./nelvi.sh`，选择 **Update**，选中旧的 Docker 安装，设置可选的桌面客户端构建，然后确认 **Run one-time FORCE conversion**。

转换会先构建目标发行版，然后以逻辑方式将 PostgreSQL 导出并导入到一个单独的新卷中。它会保留旧的 Docker 容器和卷，并在 `NELVI_HOME` 下写入私有日志。之前失败的迁移尝试不会阻塞新的目标 ID。不要删除现有的 Docker 卷、日志目录或备份。

新的运行时会使用不同的实例/Compose 项目标识。公开端口可能与旧的（但已停止的）容器仍在发布的端口冲突；目标端口的安全由规范的主机启动器负责。离线测试并未证明真实的 Docker 迁移可行。

在机器转换成功后，旧版转换代码将从**下一个**源代码构建中移除。本软件包的版本仍为 `26.11.0.2611174`。
