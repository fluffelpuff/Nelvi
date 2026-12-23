[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi 发行版配方

本仓库可以包含多个**构建时配方**，但一个已构建的 Nelvi 镜像和一个运行中的 Nelvi 实例只包含恰好一个选定的发行版。

当前的配方：

- `nelvi/` — 完整的官方 Nelvi 系统界面。
- `nelvi-minimal/` — 只有文件、设置和系统信息；作为自定义发行版架构的证明而保留。

每个配方都使用 `nelvi.distribution/v1`，并定义制品选择、生命周期策略、基础产品品牌和显示默认值。由 `distribution.json` 选定的品牌资源位于配方的 `branding/` 目录下，并由发行版构建器复制到唯一的运行时目录树中。

选定的配方会被生成到 `dist-distribution/image/`。`NELVI_DISTRIBUTION` 是构建时的选择开关，而不是运行时设置，Nelvi 也没有发行版切换器。

组织品牌不是替代的发行版。它仍只是覆盖在所选发行版标识之上的一小层。

## 每个发行版独立的构建输出（S14ad）

在 `src/` 中运行 `npm run build:distribution:variants`，会将每个配方分别生成为一个**单独的**、完整的发行版镜像，位于 `dist-distribution/variants/<配方目录>/image/`。该命令复用现有的 NAR 打包器和规范的 `nelvi-distribution build` 入口；它不会创建新的运行时格式，也不会在同一个 Nelvi 环境中安装多个发行版。

使用 `node tools/build-image-distribution.mjs --all --dry-run` 可在写入之前预览每个制品及其目标位置。若只构建一个变体，请使用 `node tools/build-image-distribution.mjs --distribution nelvi --output dist-distribution/image`（写在一行中）。支持绝对输出路径。

开发配方 `nelvi-minimal` 目前没有选择任何 NAPP；因此其生成的镜像只包含发行版清单和品牌资源。嵌入 Core 的系统应用仍归 Core 所有。`nelvi-phase6-smoke` 配方用于开发测试，并不是生产产品。这些独立镜像是**发行版内容**，而不是完整的 Docker 安装程序；主机在构建其 Core 镜像时仍只选择恰好一个发行版。

## 仅含源代码的 Nelvi 发布 ZIP

该 ZIP 不包含任何生成的 NAPP、NAR 或主机二进制文件。`nelvi.sh` 会构建主机和 Egress 二进制文件，规范的主机编译器会在发布暂存之前生成 Core 应用和选定的发行版。Core 和 File Service 的 Docker 构建使用相同的 Go 编译器。对于本地开发者测试和 CI 测试，请在 `src/` 中运行 `npm run build:distribution-artifacts`（现有的 NAR 命令行工具需要 Go 1.27.4、C 编译器以及 libpq/libcurl/hiredis 开发头文件）。`npm run check:version` 会构建并验证本地测试制品。需主动启用的冒烟测试配方的调用方摘要由维护者的版本同步更新，并在构建时校验，绝不会被悄悄替换。
