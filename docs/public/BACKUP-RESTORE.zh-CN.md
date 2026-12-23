[English](BACKUP-RESTORE.md) · [Deutsch](BACKUP-RESTORE.de.md) · **简体中文**

# Nelvi 1.0.0 – 备份与恢复

Nelvi Core 自带一个用于 `.nelvi-backup` 格式的命令行工具（CLI）。本文档描述的是**受支持的命令集**，并不自动构成适用于每个安装的、经过测试的灾难恢复计划。

## 内容与限制

备份包含 Nelvi 的持久化状态、被引用的 Blob 对象、已安装的软件包集数据以及 Workspace 恢复数据。临时上传、Redis 流以及活动的套接字和租约状态都不是完整的恢复来源。Secrets-Master-Key **不会**写入备份，必须单独备份。

## 原生 Core CLI

在能够访问已配置的 PostgreSQL 与 Blob 持久化以及软件包集数据的环境中：

```sh
nelvi backup create --out /安全路径/nelvi.nelvi-backup
nelvi backup verify /安全路径/nelvi.nelvi-backup
nelvi backup inspect /安全路径/nelvi.nelvi-backup
# 仅限在有记录的维护窗口内，且所有 Core 实例已完全停止时：
nelvi backup restore /安全路径/nelvi.nelvi-backup
```

`verify` 和 `inspect` 检查归档的完整性和元数据。`restore` 在导入前会再次检查归档，但这并不保证整个安装无需进一步的基础设施工作即可投入运行。

## 受管实例的完整备份

主机管理器会备份整个实例：DinD 引擎的两个卷、其镜像、配置和访问凭据，以及已安装的发行版。在复制数据期间实例会被停止，之后再重新启动。

```sh
./nelvi.sh instances backup --instance ID --backup-dir /绝对路径/新文件夹 --confirm
./nelvi.sh instances backup-verify --backup-dir /绝对路径/文件夹
./nelvi.sh instances restore --backup-dir /绝对路径/文件夹 --confirm
./nelvi.sh instances restore --backup-dir /绝对路径/文件夹 --replace --confirm
```

在菜单中，“创建完整备份”位于实例下，“恢复备份”位于起始页。

- 目标文件夹必须尚不存在，并且必须位于 `NELVI_HOME` 之外。请为卷和引擎镜像预留足够的存储空间。
- 备份中包含**所有未加密的访问凭据和用户数据**。请妥善保护。
- 只恢复来自可信来源的备份；恢复后的引擎以特权方式运行。
- 恢复会保留实例名称，并需要相同的处理器架构、空闲的主机端口以及已解压的 Nelvi 源代码包。
- `--replace` 会在备份通过检查后删除现有实例及其全部数据。
- 如果恢复被中断，请再次运行同一命令。在此之前该实例处于锁定状态。
- 首次运行时会构建一个小型辅助镜像；这需要网络访问。

这一路径尚未在真实的 Docker 引擎上验证过。在依赖它之前，请先测试一次恢复。

## 受管实例：PostgreSQL 导出

主机管理器会检查正在运行的实例的身份。以下命令可用于 PostgreSQL 备份路径：

```sh
./nelvi.sh runtime audit --instance ID --json
./nelvi.sh upgrades backup-postgres --instance ID --confirm --json
./nelvi.sh upgrades backup-verify --instance ID --backup-dir /absolute/private/backup --json
```

PostgreSQL 备份不是完整的 `.nelvi-backup`。若要使用 Core CLI，必须先确定经过验证的内部引擎、正确的实例及其挂载。恢复需要一个单独商定的离线维护窗口；不存在直接在主机上启动 Compose 或自动恢复的方式。请另外在外部备份归档和密钥（secrets key）。

## 密钥比对与恢复

恢复时会将存储的密钥指纹与当前配置的密钥进行比对。`--ignore-secrets-key` 会跳过这一比对检查，但**不会解密**任何密钥。只有在经过明确评估的例外情况下才应使用此选项。`NELVI_SAFE_MODE=true` 和 `NELVI_RECOVERY_MODE=true` 是独立的运行模式；损坏的持久化状态仍必须离线恢复。

请定期测试：创建归档，在独立的目标系统上校验，使用等效的配置和密钥执行实际的恢复测试，并检查登录以及文件和应用访问。参见[运维](OPERATIONS.zh-CN.md)和[安全](SECURITY.zh-CN.md)。
