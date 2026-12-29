# 本地 IdP 的公开测试证书

`oidc-test-key.pem` 和 `oidc-test-cert.pem` 是明确公开、可替换的自动化测试资产，不包含真实服务凭据，不得用于生产。该证书只为浏览器的 HTTPS authorization endpoint 提供本地 TLS。Discovery、Token 和 JWKS 仍使用原 HTTP 开发 IdP，Issuer 与 JWT 校验保持既有规则。

只有 `v0.7.0-oidc-login.spec.ts` 和 `v0.96.0-account-identity-linking.spec.ts` 的隔离测试上下文信任该自签证书。没有更改全局浏览器证书校验、生产前端 HTTPS 校验、后端 TLS 校验或生产构建方式。

在当前目录重建测试证书可执行以下命令。证书的实际有效期、指纹和本轮使用身份保存在 Task 4 报告中。

```sh
openssl req -x509 -newkey rsa:2048 -noenc -keyout oidc-test-key.pem -out oidc-test-cert.pem -days 3650 -subj '/CN=MoeURL public test IdP' -addext 'subjectAltName=IP:127.0.0.1,DNS:localhost'
```

每个 worker 的 HTTPS 端口为其 OIDC HTTP 端口加 1000。Compose 仅向 loopback 发布这些端口，四个 worker 使用不同应用、IdP 和数据库。IdP 收到退出信号时关闭两个 listener 及连接。
