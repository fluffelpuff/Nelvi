[English](TUI-SETUP.md) · [Deutsch](TUI-SETUP.de.md) · **简体中文**

# Nelvi 主机设置

运行 `./nelvi.sh` 打开原生的 Go 主机管理器。使用 `./nelvi.sh install` 启动安装向导，或使用 `./nelvi.sh update` 更新现有的受管实例。英文是默认语言；德语仍需显式选择。

向导会询问实例、组织、公开 URL、产品功能和管理员。没有引擎选择。Workspace 和可选的 Compose 发布是产品功能，而不是部署架构。

查看技术清单和进行验证：

```sh
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance ID --json
```

所有服务操作都针对经过验证的内部守护进程。现有的卷归属和前向恢复约定是强制性的。
不会自动转换或删除不受支持的历史安装。桌面应用的构建有其自己的、仅用于构建的界面。
参见[安装](../docs/public/INSTALLATION.zh-CN.md)。
