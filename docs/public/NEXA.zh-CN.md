[English](NEXA.md) · [Deutsch](NEXA.de.md) · **简体中文**

# Nelvi 1.0.0 – 使用 Nexa 编写的应用

Nelvi 应用和 Compose 页面使用 **Nexa** 编写。界面和逻辑位于同一个程序中。Nexa 编译器 `nexac` 将源文件（`.nxsh`）编译为程序（`.nxb`），该程序存放在应用（`.napp`）中，并在客户端中按窗口各自运行于独立的虚拟机内。Core 不执行任何应用逻辑。

语言本身在 Nexa 的文档中说明。本页说明 Nelvi 额外提供的内容。

## 最小示例

```text
@use nelvi "nelvi"

component Main() {
	fn greet() {
		nelvi::Notify("来自 Nelvi 的问候", "success");
	}

	viewnml {
		<section title="欢迎" description="" icon="" variant="">
			<button label="问候" icon="" tone="primary" presentation="normal" active={false} disabled={false} busy={false} on:click={greet} />
		</section>
	}
}
```

程序从组件 `Main` 开始。入口文件所在文件夹中的其他 `.nxsh` 文件会一同编译。

## Nelvi 提供的内容

声明位于 `src/sdk/nexa`，以及每个通过 `ndk create` 创建的项目中的 `sdk/nexa` 下：

- `nelvi.nxsh`：函数和事件及其数据类型（`nelvi::Name`）。
- `nelvi-ui.nxsh`：界面标签。
- `nelvi-lib.nxsh`：现成的构建模块和辅助函数，它们本身也用 Nexa 编写。

NDK 参考文档（`NEXA_API.md`、`NEXA_COMPONENTS.md`）列出了所有函数及其对应的 Core 方法和权限，以及所有标签。

## Core 函数

每个 Core 函数恰好调用 [App API](APP-API.zh-CN.md) 中的一个方法。Core 在每次调用时都会检查登录状态、组织和权限。程序中存在某个函数并不代表拥有权限：所需权限必须写入 `app.json` 并授予用户。

- 对 Core 的调用需要在 `async fn` 中使用 `await`。
- `nelvi::Name(…)` 在出错时结束处理程序。`nelvi::TryName(…)` 将错误作为第二个返回值返回。
- 设置或后台任务结果等自由格式的值以 JSON 文本形式传递。

## 窗口

一个应用的所有窗口使用同一个程序。每个窗口都有自己的虚拟机和状态。

Nexa VM 是 Nexa 发行版中的成品程序。Workspace 在登录后立即在后台加载并检查它一次。所有窗口都使用这个已加载的 VM，因此只需启动窗口自身的实例。Service Worker 会在首次加载后存储该 VM。在预加载完成前打开的窗口会等待同一次加载。

- `nelvi::OpenWindow(windowType, parameters)` 打开清单中声明的窗口。`nelvi::LaunchParameter(name)` 在该窗口中读取传入的值。
- `nelvi::SetCommand(…)` 为命令面板、菜单和快捷键注册一个命令。执行时会收到带有该命令 ID 的事件 `CommandInvoked`。
- `nelvi::PickFile(…)`、`nelvi::PickFiles(…)` 和 `nelvi::UploadFile(…)` 使用 Nelvi 的文件对话框，并需要 `nelvi.files.use`。
- `nelvi::Translate(key, parameters)` 从应用的语言文件中读取文本。当用户切换语言时，会收到事件 `LocaleChanged`；此时应用应重新读取其文本，而不是重启窗口，以便保留已输入的内容。
- `nelvi::SetUnsaved(true)` 报告窗口存在未保存的更改。此后关闭窗口、退出应用和注销时会先进行询问；保存或放弃更改后，应用用 `false` 重置该值。

事件由标签 `<hostEvent name="CommandInvoked" on:raised={handler} />` 接收；名称不带 `nelvi::` 前缀。

## 界面

`nelvi-ui.nxsh` 中的标签是唯一可见的元素。HTML、自定义样式表、DOM 访问和 JavaScript 均不可用。标签需写明其所有属性。列表通过 `<for>` 和行组件构建。所有应用都可以使用各种显示变体；应用的名称或 ID 不会触发任何特殊显示。

结构和行为遵循[桌面 UX 标准](DESKTOP-UX.zh-CN.md)。

## 限制

- 虚拟机运行在浏览器沙箱中，不掌握任何访问凭据。无法访问任意网络、浏览器存储和 Node.js 模块。
- 程序大小最多为 1 MiB（`MaxNexaProgramBytes`）。
- Nelvi 会限制每个窗口的内存、运行时间和调用次数。
- 只有为该 Nelvi 安装的 Nexa 版本构建的程序才能运行。该版本记录在 `src/nexa-release.json` 中。`./nelvi.sh update-nexa` 会获取最新的 Nexa 发行版，从其 `SHA256SUMS` 中获取校验和，用新编译器编译所有应用和示例，之后才写入该文件。在 Nexa 测试版期间，标签带有标识，而文件保留版本号，例如标签 `v1.0.0-beta.2` 对应 `nexa-1.0.0-…` 文件；`nexa-release.json` 同时记录两者。因此，Nexa 更新总是伴随一个新的 Nelvi 版本。
- `ndk validate` 会编译程序并检查其函数的权限。应用的行为必须在 Nelvi 中测试。

源代码出处（内部单体仓库）：`src/sdk/nexa`、`src/frontend/src/app/apps/nexa`、`src/backend/internal/narsource/nexa.go`。
