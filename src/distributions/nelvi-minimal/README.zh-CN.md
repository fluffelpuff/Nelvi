[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi Minimal 发行版配方

`nelvi-minimal` 证明了可以在不分叉 Core 的情况下，用同一个 Nelvi Core 构建出不同的镜像组成和基础品牌。

它不选择任何可选的发行版制品。共享的 Core 嵌入了 `nelvi.admin-center`、`nelvi.files`、`nelvi.settings` 和 `nelvi.terminal`；它们不可变的 Core 归属和用户权限与发行版无关。此配方带有自己的 `distribution.json` 和品牌资源。

使用 `npm run build:distribution:nelvi-minimal` 构建。结果会替换位于 `dist-distribution/image/` 的唯一镜像暂存树；它绝不会与另一个发行版一起安装在同一个运行中的实例里。
