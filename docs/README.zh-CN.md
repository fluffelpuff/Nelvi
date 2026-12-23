[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi 1.0.0 – 文档门户

[公开文档](public/README.zh-CN.md)是 Nelvi 1.0.0 **唯一具有权威性的产品规范**。其[技术接口](public/TECHNICAL-SPECIFICATIONS.zh-CN.md)和[运维指南](public/DEPLOYMENT.zh-CN.md)已经整合。在发布检查通过之前，这套文档仍是草稿。

英文是文档的主要语言。每个页面也提供德语（`.de.md`）和简体中文（`.zh-CN.md`）版本；如果译文与英文不一致，以英文页面为准。

## 职责划分

- `public/` – 公开文档，与版本绑定，只能通过白名单导出
- `NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.md` – 内部前端构建与 Docker 范围约定
- `NELVI-NDK-BUILD-CONTRACT.md` – 内部 NDK 打包约定

## 维护与导出

```sh
cd src
npm run check:documentation
npm run audit:documentation
npm run export:documentation
```

针对 NAR、Nexa、应用 API 和运维的源代码检查只在完整的单体仓库中运行。前端 Docker 容器有意不包含任何 Go 后端文件。对公开文档的更改必须通过所有检查；其他文件只有在加入 `docs/public/manifest.json` 之后才能导出。

更多入口：[项目概览](entrypoints/README.zh-CN.md)和[发布状态](entrypoints/RELEASE.zh-CN.md)。
