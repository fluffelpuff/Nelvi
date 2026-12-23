[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Workflow — NService 参考项目

参考应用的源代码。请使用 `sdk/` 中由 NDK 生成且未经修改的 SDK、现有的 Core host-call 桥以及 NAR 打包约定。

先在本地运行 `node --test test/*.test.mjs`，然后运行 `ndk validate .` 和 `ndk build`。通过 Admin Center 安装生成的 `dist/org.example.workflow.nservice`。NService 容器需要已配置的 Docker Engine；单元测试不会模拟网络隔离或 Docker 部署。

方法：`run` 和 `queue-receipt`。要求已安装 `profile` 和 `documents` 两个参考服务，它们处于活动状态并分配给同一个组织。使用现有的 `services.invoke` 传输和已声明的方法。`queue-receipt` 需要 Core 节点上现有的 PHP NAR 工作进程执行器；服务容器本身运行 Node.js。该示例有意保持离线：它不会进行 SMTP 调用或公共互联网调用。
