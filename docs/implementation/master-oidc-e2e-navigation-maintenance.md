# 合并后 OIDC 导航测试维护

## 1. 原始失败与范围

PR #517 的准确候选 `23c29df1d0d67860f4593df58cab58f2b0f9a8ac` 在 [CI 52769808523](https://github.com/TomyJans/MoeURL/actions/runs/52769808523) 通过 11/11 jobs，单次实际 4 workers E2E 为 586/586。正常 squash 合并后的 master `52e3e935fcc806dd3cf23eca68d1fbd81e3bc1f1` 在 [CI 52774386271](https://github.com/TomyJans/MoeURL/actions/runs/52774386271) 为 10/11 jobs 成功，实际 4 workers E2E 为 585/586。两次运行分别留证，候选通过不替代合并后的结果。

唯一失败为 `web/e2e/v0.96.0-account-identity-linking.spec.ts` 中 `same-session-user` 在实际 IdP 导航期间更换 Session 的场景。原错误依次包含 60,000 ms test timeout、`route.continue: Route is already handled!` 和 `page.unroute` 超时。QR 场景没有失败。Frontend Coverage 仍为 310 文件、7,793 项及四项 100%。

原始归档为 166,056,447 bytes，SHA-256 为 `4fb2bdc2334458a872399a8412bed2f78b0253d329f7faf5f961f8e79e55fb6c`。仅在内存校验并提取 15,477 bytes 的唯一失败 `error-context.md`，未保存整份 ZIP。该失败前缀没有 trace 或截图，不能据此确定原 CI 的精确时序。原失败记录保留。

## 2. 同步缺陷与最小调整

这组三场景原先先等待确认按钮点击完成，再等待拦截到授权导航，随后更改账号或 Provider，最后释放导航。Playwright 点击可能等待自己触发的导航完成，而导航又由后续测试步骤持有。真实 Chromium 的独立 HTTP fixture 确认默认点击在这条等待链上超时。该机制与原失败一致，但独立 fixture 不能补成原 CI 缺失的 trace。

调整只作用于 Provider 停用、同账号重新登录和切换其他账号这三个实际 IdP 导航场景。确认点击传入 `noWaitAfter: true`，随后仍等待真实授权请求被拦截，完成原变更，再释放真实导航。`finally` 先释放 gate，若 handler 已到达则等待其结束，再移除路由。该清理顺序沿用相邻管理员重置密码场景。

原有返回 `/profile`、面板可见、未绑定状态、当前账号 ID 和错误提示五项断言全部保留。没有产品代码、API、权限、数据库、依赖、超时、重试或跳过配置变化。

## 3. 本地验证与限制

工作目录为 `C:/Users/TomyJan/.codex/worktrees/moeurl-master-oidc-e2e-fix/MoeURL`，分支为 `fix/master-oidc-e2e-sync`，基线为 `52e3e935fcc806dd3cf23eca68d1fbd81e3bc1f1`。本地证据根为 `.tmp/master-oidc-e2e-fix/`。

- Node 26.3.0、Playwright 1.66.1、Chromium 161.0.8219.4 的机制探针以默认点击连续 3 次确认导航等待超时，再以 `noWaitAfter: true` 连续 3 次确认点击返回、真实路由到达、变更点和最终导航，退出 0。脚本、结构化结果和日志为 `held-navigation-probe.cjs`、`held-navigation-probe.json`、`held-navigation-probe-v2.log`。这是同步机制验证。
- 通过只读使用既有 v0.98 `web/node_modules` 的 junction 复用同版本依赖，无安装及 lockfile 改动。首次 pnpm 子进程错误使用 PATH 中 Node 22.23.4，并在尝试依赖检查时被无 TTY 保护终止，没有安装。随后用明确 Node 26.3.0 直接调用包 CLI。
- 在 `web/` 运行 `node node_modules/eslint/bin/eslint.js e2e/v0.96.0-account-identity-linking.spec.ts`，退出 0，日志 `lint-v2.log`。
- 显式 E2E TypeScript 使用 `node node_modules/typescript/bin/tsc --ignoreConfig --noEmit --target ES2022 --module ESNext --moduleResolution Bundler --strict --skipLibCheck --types node e2e/v0.96.0-account-identity-linking.spec.ts`，退出 0，日志 `tsc-v3.log`。较早调用遗漏 TypeScript 6 要求的 `--ignoreConfig`，其失败另留存。
- `node node_modules/@playwright/test/cli.js test --list --grep 'changes during actual IdP navigation'` 发现全部三个场景及 setup，共 4 项，退出 0，日志 `discovery-v2.log`。Discovery 没有运行应用 E2E。
- `budget-local-app-v1.json` 盘点全部 10 个受控临时根，总计 12,725,281,632 bytes，预留 256 MiB 后超出 12 GiB，总预算脚本退出 1。Docker 预留后仍低于独立 6 GiB 上限。没有启动本地准确应用构建和应用 E2E，没有复用旧镜像作为准确 master 的产品证据。

## 4. 交付边界

准确修复候选的独立审查、PR CI、正常合并和新 master CI 分别按提交 SHA 留证。上述本地结果不替代这些门禁。没有发布或部署。
