# 本地 IdP 的公开测试证书

`oidc-test-key.pem` 和 `oidc-test-cert.pem` 是明确公开、可替换的自动化测试资产，不包含真实服务凭据，不得用于生产。该证书只为浏览器的 HTTPS authorization endpoint 提供本地 TLS。Discovery、Token 和 JWKS 仍使用原 HTTP 开发 IdP，Issuer 与 JWT 校验保持既有规则。

信任该自签证书的范围限定为实际访问本地 HTTPS 授权入口的隔离上下文，即 `v0.7.0-oidc-login.spec.ts`、`v0.31.0-oidc-provider-templates.spec.ts` 和 `v0.96.0-account-identity-linking.spec.ts` 的规格上下文，以及 `v0.9.0-system-settings.spec.ts` 显式创建的 `visitorContext`。v0.9 的管理员 `page` 和仅验证本地登录恢复的 `restoredContext` 保持默认校验。初版仅接入 v0.7 与 v0.96，曾遗漏 v0.31 两场景和 v0.9 一场景，独立审查 M1 后已用真实失败与定向回归补齐。没有更改全局浏览器证书校验、生产前端 HTTPS 校验、后端 TLS 校验或生产构建方式。

在当前目录重建测试证书可执行以下命令。证书的实际有效期、指纹和本轮使用身份保存在 Task 4 报告中。

```sh
openssl req -x509 -newkey rsa:2048 -noenc -keyout oidc-test-key.pem -out oidc-test-cert.pem -days 3650 -subj '/CN=MoeURL public test IdP' -addext 'subjectAltName=IP:127.0.0.1,DNS:localhost'
```

每个 worker 的 HTTPS 端口为其 OIDC HTTP 端口加 1000。Compose 仅向 loopback 发布这些端口，四个 worker 使用不同应用、IdP 和数据库。IdP 收到退出信号时关闭两个 listener 及连接。

标准 Compose 使用上级目录的 `Dockerfile.oidc`，将原 provider、client-auth 和本目录的两份公开资产 COPY 到镜像内的 `/test` 布局。四个 worker 各自启动独立容器，避免依赖 Windows 宿主的文件 bind mount。未设置 `MOEURL_E2E_OIDC_IMAGE` 时，每个 worker 使用 `${composeProjectName}-oidc-test` 独立 tag，在启动前同步构建自身镜像。替换证书后按原 `pnpm test:e2e` 入口执行会重新构建。设置该变量使用外部 tag 时，全部 worker 跳过 IdP 构建。替换证书后须先重新构建该外部镜像，再运行测试，否则仍会使用原镜像内的旧证书。
