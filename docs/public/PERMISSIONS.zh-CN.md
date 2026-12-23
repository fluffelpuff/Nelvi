[English](PERMISSIONS.md) · [Deutsch](PERMISSIONS.de.md) · **简体中文**

# Nelvi 1.0.0 – 权限与安全边界

## 多项相互独立的检查

应用是否可见、可用，取决于**软件包状态**、**组织授权/目标受众**、**用户权限**以及**具体 API 操作的权限**。这些检查不能相互替代。安装软件包既不等于在整个组织内授权该软件包，也不等于允许执行任意 API 调用。

- 清单（manifest）列出所需的权限，并可选地指定用于目录可见性与启动的 `launchPermission`。
- Core 为每个方法定义 `appCallable`、可选的静态 `permissions`，以及必要时的 `dynamicPermission`。
- 动态方法（例如 `entities.*`、`files.*` 和 `settings.*`）还会额外检查资源和租户上下文。
- 租户边界始终限定在直接组织及其被允许的下级组织内。听起来具有全局性的管理权限并不会自动获得对其他租户分支的访问权。

## 服务能力

`nelvi.services.invoke` 是面向容器服务的声明式能力（capability）。它只允许通过现有的 NService 主机桥（host bridge）调用该服务自身 `service.serviceDependencies` 清单中授权的 API 方法。Core 还会检查双方的 API 权限、服务版本、组织归属以及运行就绪状态。该能力不是用户权限，不会为应用或已登录用户提供额外的 RPC 访问。

## 软件包信任

NAR 签名使用 Ed25519。加密签名验证成功**并不**意味着某个具体的 Nelvi 安装将签发者视为可信。获得授权的管理员必须另行遵循安装与信任策略。

## Nexa

程序只能访问 Nelvi 提供的函数和标签；浏览器 API 与 Node API 均不可用。这一边界是对服务器端授权的补充，但**不能**取代它。

## 诊断与发布

NDK 会校验软件包结构及部分源数据。NAR 安装诊断会检查更多状态，但不会测试所有真实的运行路径。在生产使用之前，必须在 Nelvi 实例中检查应用的权限、组织切换、启动行为和副作用。

更多细节见 [App API 目录](APP-API.zh-CN.md)、[组织模型](ORGANIZATIONS.zh-CN.md)和 [NAR 规范](NAR.zh-CN.md)。
