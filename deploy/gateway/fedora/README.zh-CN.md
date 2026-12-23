[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Fedora 独立网关

使用发行版**现有的 Nginx 服务**（`dnf install nginx` 和 `systemctl enable --now nginx`），而**不要**使用另一个网关容器或服务。将 `NELVI_PUBLIC_HOST`、`NELVI_TLS_CERT` 和 `NELVI_TLS_KEY` 替换为真实的主机名和 TLS 证书路径（`envsubst '${NELVI_PUBLIC_HOST} ${NELVI_TLS_CERT} ${NELVI_TLS_KEY}'` 或等效方式）后，将模板作为 Nginx `conf.d` 包含文件安装。

在执行 `systemctl reload nginx` 之前，先用 `nginx -t` 测试完整配置。

在 Fedora 上，前端 Compose 服务只能发布 `127.0.0.1:18080:8080`。公开的 :443 端口归主机的 Nginx 所有，而不归 Nelvi Docker。Core 和浏览器要保持相同的 `NELVI_PUBLIC_ORIGIN=https://<host>`。

切勿将主机网关放入主 Compose 项目中。对主机或 Docker 的手动 root 操作不在包装器的授权保证范围之内。

## 受管更新

使用 `./nelvi.sh update` 进行直接的容器更新。
网关会转发到受管实例已发布的回环端口。其外部 TLS 配置必须由主机运维者验证。不支持历史上的 Node 部署包装器，也不支持在主机上直接进行 Compose 更新。
