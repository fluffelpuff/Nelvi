[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Documents — NService 参考项目

参考应用的源代码。请使用 `sdk/` 中由 NDK 生成且未经修改的 SDK、现有的 Core host-call 桥以及 NAR 打包约定。

先在本地运行 `node --test test/*.test.mjs`，然后运行 `ndk validate .` 和 `ndk build`。通过 Admin Center 安装生成的 `dist/org.example.documents.nservice`。NService 容器需要已配置的 Docker Engine；单元测试不会模拟网络隔离或 Docker 部署。

方法：`save`、`read`、`versions`。只使用规范的软件包集 File Service 和一次性传输票据。需要 `nelvi.files.use`。事件使用命名空间 `org.example.documents.saved`。每个服务软件包集都有各自独立的文件范围。
