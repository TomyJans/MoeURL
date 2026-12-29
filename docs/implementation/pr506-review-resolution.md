# PR #506 审查处理与集成记录

## 候选与环境

本轮从 `feat/v0.95-oidc-group-mapping` 的 `0a61e333f67dbf6641c910cd847d4ba1c0e7942f` 开始处理 Codex 与 CodeRabbit 意见。既有已推送历史保持原样，原 head 没有签名。

审查修复提交为 `7d53aca5d5a1ed781c99de5f7aa92f9f96f3f725`。随后通过普通 merge 将 `master` 的 `2c1c995d88333b7c314bff6d018e11bced2c5df4` 合入功能分支，得到 `638603ec05d23db72de9a1fab7beea4facdf35db`。这两个新提交均通过本机 GPG 签名验证，`git log` 的签名状态为 `G`。没有 rebase 或强推。

master 包含已合并的 PR #505，以及 Chart.js 4.6.4、vue-i18n 11.6.0、vue-router 5.7.7、Vuetify 4.4.2、Vite 8.4.6。Node.js 26.3.0、pnpm 11.5.0 下的 `web/` 内 `pnpm install --frozen-lockfile` 已通过。曾在仓库根目录使用 `pnpm --dir web` 时由 Corepack 选中 12.23.0 并被版本检查拒绝，改在正确工作目录执行后成功，没有修改版本要求或锁文件。

## 意见裁决

| 来源与问题 | 处理与验证 |
| --- | --- |
| Codex P1，四 worker 的 baseURL 被 controller 固定为槽位 0 | 已通过 Playwright 1.66.1 的真实 controller、4 个 Chromium worker 和独立状态服务验证为误报，保留现有架构。worker 在设置 `TEST_PARALLEL_INDEX` 后重读配置。永久回归检查 `page`、`request`、`page.request`、手工 context、baseURL fixture、`testInfo.project.use.baseURL` 和替换 worker 的槽位保留。用例主动触发一次受控重试，用于验证替换 worker。 |
| Codex P2 与 CodeRabbit，并发 Provider 撤权与账号权限解析 | 同一根因统一修复。migration 00052 的触发器先按账号 ID 稳定顺序锁定受影响 `app_user`，再删除自动组关系。保留真实缺组时的失败关闭行为。真实 PostgreSQL 回归覆盖双方锁顺序、计数间隙和重叠 Provider。 |
| CodeRabbit，JSON 解码静默替换不成对代理转义 | 解码前校验 Unicode surrogate 配对，拒绝异常单字符串和数组元素，保留合法 U+FFFD、正常代理对和字面转义文本。 |
| CodeRabbit，随机 UUID 的大写形式偶尔仍为规范值 | 测试改用固定且包含字母的 UUID，再转换为大写。 |
| CodeRabbit，持久化前目标组失效被报告为基础设施错误 | 触发器使用 SQLSTATE `23514` 与具名约束，Provider create/update 只将这一组合映射为 `ErrInvalidInput`，其他数据库故障保持原分类。真实 PostgreSQL 覆盖目标在校验后被删除的竞态。 |
| CodeRabbit，共享权限在测试体超时后无法清理 | OIDC 映射用例改为依赖独立 API 会话和 45 秒 teardown 时限的 fixture，首先恢复共享权限，再独立清理 Provider、短链和自定义组。永久运行时回归覆盖测试体超时及资源删除失败，并由后续 worker 读取恢复结果。 |
| CodeRabbit，仅保留 claimName 的创建草稿被模板直接清空 | 模板替换判断加入非空声明名称。真实页面回归验证取消保留草稿、确认替换清空草稿，且没有业务写入。 |
| CodeRabbit，冲突恢复按钮缺少翻译 | 补齐中英文 `oidc.reloadLatest`，用实际翻译实例验证两套语言。 |

两个运行时回归分别通过 `pnpm test:e2e-routing` 与 `pnpm test:e2e-cleanup` 执行，并接入既有 E2E job。普通 Vitest 和前端 coverage 不承担浏览器运行时探针。完整业务 E2E 继续保持单 job、一次共享镜像构建、一次四 worker 命令。

## Additional comments

省略 `groupMapping` 的现有请求合同是完整替换，省略时保存禁用的空配置并清空当前 Provider 派生关系。已在设计与技术基线中明确。保留 TypeScript 的可选字段，以继续表达服务端允许省略的既有协议，没有将可选建议扩展为客户端接口变更。

技术基线已分别描述未知 claim 值与缺失 claim。未知值允许登录并清空当前身份来源旧授权，缺失 claim 等异常输入拒绝登录，两者由独立浏览器断言覆盖。

## 证据边界

审查修复提交前的 OIDC 包结果为 Go 1.26.12、Docker PostgreSQL 18，原始覆盖率 99.0%，业务目标覆盖率 100.00%。permission 包测试输出原始覆盖率 100.0%，但早期未引用的 PowerShell coverage 参数未生成预期 profile，该次结果没有被当作正式 coverage threshold 证据。

早期页面和双语回归在 Node.js 22.23.4 下得到预期的 3 项 RED，随后在 Node.js 26.3.0 下完成 GREEN。Node.js 26.3.0、pnpm 11.5.0 的 4 文件 87 项通过记录包含迁出前的 2 个 API 运行时探针，不能与当前普通 Vitest 用例数量混写。迁出后独立 cleanup 命令再次 2/2 通过。

合并后候选的最终本地结果、准确命令与环境以本节后续记录和 `.tmp/v0.95.0-host-e2e/pr506-final-*.json`、对应原日志为依据。完整目标 CI、PR 合并与正式发布独立记录，历史本地结果不代替这些证据。

## 合并后本地门禁

以下命令对应代码候选 `638603ec05d23db72de9a1fab7beea4facdf35db`。运行时为 Windows、Node.js 26.3.0、pnpm 11.5.0、Go 1.26.12 与 Docker 29.10.2。前端使用已冻结安装的 master 新锁依赖，后端设置 `GOTOOLCHAIN=local`、`MOEURL_TEST_REQUIRE_DOCKER=1`。

| 门禁 | 命令与结果 |
| --- | --- |
| 后端完整 coverage | 仓库根目录执行 `go test -p=1 -count=1 -coverprofile=<absolute>/pr506-final-backend.cover ./...`，退出码 0。业务目标 threshold 100.00%，threshold 脚本 10/10 通过。OIDC 原始 coverage 99.0%，permission 100.0%。 |
| 后端静态检查 | 仓库根目录执行 `go vet ./...`，退出码 0。 |
| SQLC 生成 | `.tmp/sqlc-bin/sqlc.exe` 确认为 v1.30.0，执行 `generate` 后 `internal/db/sqlc` 零 diff，且无未跟踪生成文件。 |
| 前端完整 coverage | `web/` 执行 `pnpm test:coverage`，300 文件、7,438 项通过，790.17 秒，statements、branches、functions、lines 均为 100%。 |
| 前端类型 | `web/` 执行 `pnpm typecheck`，退出码 0。 |
| 前端 lint | `web/` 执行 `pnpm lint`，退出码 0，0 errors、7 个既有 fixture warnings。 |
| 前端构建 | `web/` 执行 `pnpm build`，退出码 0。 |
| 真实四 worker 配置 | `web/` 执行 `MOEURL_E2E_BROWSER_CHANNEL=chrome pnpm test:e2e-routing`，1/1 通过。槽位 0 至 3 使用端口 55728 至 55731，受控替换后的 worker 4 保留槽位 0。 |
| 独立清理时限 | `web/` 执行 `pnpm test:e2e-cleanup`，2/2 通过。测试体 500 毫秒超时后，700 毫秒的恢复响应仍等待完成；Provider 删除失败时，权限、短链和自定义组恢复继续完成，原测试错误保留。 |

上述运行时回归只验证测试基础设施的隔离与清理行为。它们与真实应用的完整 OIDC 浏览器场景、全站 E2E、目标 CI、PR 合并和正式发布分别记账。

后端 profile 为 `.tmp/v0.95.0-host-e2e/pr506-final-backend.cover`，748,612 bytes，SHA-256 为 `4BC2B1C2D79D1AA2288870C6B261FB7BFAC90BD102498F2E1EB82C715FB3DB79`。完整 profile 和原日志保留。PowerShell 以单个带引号参数传入绝对 coverage 路径，已核验 profile 实际存在。本轮 Windows 环境缺少可用 CGO 编译器，当前代码候选的 race 由目标 CI Backend Security 独立验证。

## 远程交付边界

本记录作为门禁后文档提交，记录的本地代码候选仍为 `638603ec05d23db72de9a1fab7beea4facdf35db`。文档提交时尚未运行最终 head 的目标 CI，也尚未在 GitHub 完成逐条回复与线程关闭。后续普通 push、9 条线程回执、2 条 Additional comments 裁决和最终准确 head 的全部 checks 结果，统一补充到 PR #506 描述及审查总结。仓库静态记录不预先声明这些结果，也不因远程完成而改写历史证据。PR 合并与发布未获本轮授权，保持未执行。
