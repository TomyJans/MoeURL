# PR #505 Vuetify 4.4.2 适配验证

## 变更与原因

2026-12-29，在 `fix/pr505-vuetify-compat` 分支、PR head `bd50b5973a3be71b301146bf1e8e28f214b1ffd3` 上保留 Vuetify 4.4.2 升级，修正 CSV 自定义列映射 E2E 的触屏激活定位。

原始 [Actions 运行](https://github.com/TomyJans/MoeURL/actions/runs/52369593977/job/161982035258)中，`E2E shard 4/4` 为 126 passed、1 failed、4 未运行，其余三个 shard 均通过。失败发生于 `v0.83.0-csv-column-mapping.spec.ts` 的中文 390 px 场景，`activate()` 查找 `role="combobox"` 祖先时超时。

Vuetify [上游变更](https://github.com/vuetifyjs/vuetify/commit/3f92947dc9b2c079261410b0ff95c39a4763022b)将 combobox ARIA 属性移到输入框。输入框自身仍设置 `pointer-events: none`，原先依赖 combobox 祖先的触屏定位失效。现在先按角色和可访问名称定位输入框，再操作同一 `v-field` 内的可见下拉按钮，与仓库 v0.87、v0.88 E2E 的既有方式一致。

桌面键盘操作、选项关闭等待、所有业务和隐私断言保持原有要求。此次没有 API、数据库、权限、产品运行代码或工作流变化。

## 本地验证

前端命令在独立工作树的 `web` 子目录执行。运行时为 Node.js 26.3.0、pnpm 11.5.0、Go 1.26.12、Chrome 159.0.8154.113，依赖通过 `pnpm install --frozen-lockfile` 安装。

使用本地 Go 应用和独立 `postgres:18-alpine` 容器，应用／数据库端口分别为 18505／18506，迁移执行至 51。浏览器环境设置 `MOEURL_E2E_SKIP_DOCKER=1`、`MOEURL_E2E_PORT=18505`、`MOEURL_E2E_COMPOSE_PROJECT=moeurl-e2e-pr505-compat`。原始 CI 使用 Node.js 26.15.0，本地使用 26.3.0。这属于本地 fallback 验证，未执行标准 Dockerfile 构建。

| 验证 | 命令与结果 |
| --- | --- |
| 修复前复现 | `pnpm test:e2e e2e/v0.83.0-csv-column-mapping.spec.ts --grep 'zh-CN 390px' --output ../.tmp/pr505-evidence/red-results --reporter line`，初始化通过，场景在与 CI 相同的 XPath 超时，退出码 1。 |
| 完整受影响文件 | `pnpm test:e2e e2e/v0.83.0-csv-column-mapping.spec.ts --output ../.tmp/pr505-evidence/green-results --reporter line`，7/7 通过，含初始化和中英 1280／390／320 px 六场景，37.7 秒，退出码 0。 |
| ESLint | `pnpm exec eslint e2e/v0.83.0-csv-column-mapping.spec.ts`，退出码 0。 |
| E2E 严格类型 | `pnpm exec tsc --ignoreConfig --noEmit --strict --target ES2022 --module ESNext --moduleResolution bundler --types node --skipLibCheck e2e/v0.83.0-csv-column-mapping.spec.ts`，退出码 0。 |
| 前端构建及产品类型 | `pnpm build`，包含 `vue-tsc --noEmit`，退出码 0。 |
| 差异检查 | `git diff --check`，退出码 0。 |

首次单文件类型检查因 TypeScript 6 要求显式 `--ignoreConfig` 而退出，补齐参数后通过。未更改 TypeScript 配置或检查门槛。构建产生的三份 public discovery 文件已恢复为原始内容。

## 证据与清理边界

本机 `.tmp/pr505-evidence/` 保留 `red.log`、`green.log`、`build.log`、迁移日志、失败上下文、运行身份、写入读回结果和场景截图。该目录不纳入 Git。大型验证前双 `.tmp` 盘点约 9.57 GiB，预留 600 MiB 后通过活动、累计和 Docker 缓存预算。

独立应用已停止，专属 PostgreSQL 容器和匿名卷已删除，18505／18506 无监听。临时应用二进制和迁移启动器已删除。本地结果仅覆盖上述场景，完整 E2E 以修复提交的目标 Actions 为准。
