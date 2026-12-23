[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# 受管运行时（内部架构）

Nelvi 为每个受管实例使用一个专属的内部 Docker 守护进程。主机的 Docker 引擎承载该实例、其数据卷和入口端口；它不会直接运行 Nelvi 服务栈或应用工作负载。Go 主机管理器负责创建并验证内部引擎。不提供其他引擎模式。

请使用源代码发行版中的 `./nelvi.sh install` 和 `./nelvi.sh update`。`./nelvi.sh runtime audit --instance ID --json` 会验证归属和守护进程身份。引擎只能通过其内部 Unix 套接字访问；外部的 Docker API 不会传递给内部的应用工作负载。

专属的 `nelvi-dind-ID-engine-data` 和 `nelvi-dind-ID-installation-data` 卷包含内部守护进程的状态和安装文件。不要删除它们，也不要绕过维护日志。

原生镜像的提供与受管的互联网能力无关。当前的原生出站（egress）实现需要一个经过验证的外部 Linux 边界以及运维者的清单。在该边界实现并测试之前，Docker Desktop 仍只支持镜像。任何仅限内部的防护都不会授予互联网访问。
