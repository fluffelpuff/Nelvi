[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi 应用源代码

每个目录都是一个 `nelvi.app-source/v1` 源软件包。源软件包是构建输入，而不是运行时的安装制品。

RC3.0.9 将当前全部九个 Nelvi 系统应用标记为 `prebuilt`。`nelvi-nar app` 会将每个源软件包编译为 `distributions/nelvi/artifacts/` 下的规范 `.napp`。

运行时镜像只获得已完成的制品；它不需要这些源目录即可启动应用。

## 由发行版选定的源软件包

`../release-implementations.json` 将选定的发行实现映射到应用 ID 和具体的源目录。生成的 Core 系统应用目录和仓库的 NAR 编译器使用同样的选择。每个被选中的清单都必须与其声明的 ID 和所选的发行版本相符。发行版配方必须将每个必需的应用解析到一个被选中的源；应用的归属仍由 Core 注册表定义。维护者可以注册其他实际的发行配置；安装管理员不能脱离发行约定单独选择应用实现。
