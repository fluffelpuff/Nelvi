[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# 官方 Nelvi 发行版配方

此目录是官方 Nelvi 发行版的源定义。

`distribution.json` 对制品选择、生命周期策略、基础产品品牌和显示默认值具有决定性。已完成的 NAR 文件位于 `artifacts/` 下；选定的产品品牌文件位于 `branding/` 下。应用源代码仍位于仓库层级的 `apps/` 中，不属于运行时发行版。

当前的官方系统应用都明确设置为 `required=true`、`removable=false`、`disableable=false`、`replaceable=false`、`managed=true`。这些值是发行版策略，而不是 Core 中的特殊情况。

在仓库根目录下使用 `npm run build:distribution`，或明确使用 `npm run build:distribution:nelvi` 进行构建。结果是位于 `dist-distribution/image/` 下的唯一镜像树。
