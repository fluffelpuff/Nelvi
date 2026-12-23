[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Profile — NService 参考项目

参考应用的源代码。请使用 `sdk/` 中由 NDK 生成且未经修改的 SDK、现有的 Core host-call 桥以及 NAR 打包约定。

先在本地运行 `node --test test/*.test.mjs`，然后运行 `ndk validate .` 和 `ndk build`。通过 Admin Center 安装生成的 `dist/org.example.profile.nservice`。NService 容器需要已配置的 Docker Engine；单元测试不会模拟网络隔离或 Docker 部署。

方法：`describe`（带类型的配置和服务自有数据）、`credential-ready`（只返回可选的组织密钥别名 `integration.token` 是否已绑定）。使用 `credential-ready` 之前，管理员必须先绑定一个密钥。绝不能暴露密钥值。
