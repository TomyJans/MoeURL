# PR #521 依赖更新 E2E 就绪等待维护

## 范围与根因

本次只处理 [PR #521](https://github.com/TomyJans/MoeURL/pull/521) 的失败门禁。原 head 为 `181399d2f20b9693608d76fdefd27e1755a198b5`，更新 `@tanstack/vue-query` 至 `5.108.11`。[Check Code run 52807231443](https://github.com/TomyJans/MoeURL/actions/runs/52807231443) 只有 [E2E job 163459520351](https://github.com/TomyJans/MoeURL/actions/runs/52807231443/job/163459520351) 失败，结果为 585 passed、1 failed。

失败场景是 `v0.75.2-bulk-error-feedback.spec.ts` 的英文桌面单行纠正流程。CI 快照已经显示新的 `2030-01-01T00:00:00Z` 导入值，却仍停在编辑态，未产生新的批次预览。最终日志中的账号清理超时覆盖了测试体的等待位置，不能直接据此将根因归于登录或依赖回归。

`useBulkCreate.importFile` 在等待 `File.arrayBuffer()` 时设置 `reading`，对话框据此禁用预览按钮。`setInputFiles` 返回不代表异步导入完成。测试的键盘辅助函数原先直接执行 `focus` 和 `press('Enter')`，这两项操作不会等待按钮可用，因此可能丢失预览操作；触摸分支的 `tap` 已有对应的 actionability 等待。本次仅在键盘分支增加 `expect(control).toBeEnabled()`，保留原几何、焦点、业务响应、批次标识和持久化断言，保持超时和重试配置。

维护分支正常合入 master `f4ae34450e6fabae14f51c937ef22ac7c783af6d`，签名 merge 为 `5b2b10f37e3481ffdebb4bc4c104426a83cd18db`，两个父提交分别为原 PR head 和该 master。最终依赖同时保留 vue-query `5.108.11` 与 vue-i18n `11.7.1`，没有引入另一个开放产品 PR 的变更。没有产品行为、API、权限或 migration 变化。

## 本地验证

工作目录为 `C:/Users/TomyJan/.codex/worktrees/moeurl-pr521-dependency-ci/MoeURL`，下表的前端命令在其 `web/` 下执行。Node 使用 `C:/Users/TomyJan/AppData/Local/nvm/v26.3.0/node.exe`，pnpm 使用 `D:/DevDependencies/Node/corepack/v1/pnpm/11.5.0/bin/pnpm.cjs`；浏览器为 Windows Chrome `159.0.8154.113`，Playwright 为 `1.66.1`。

| 验证 | 命令或输入 | 结果 |
| --- | --- | --- |
| 受控浏览器 RED | 真实 UI 暂停 `File.arrayBuffer`，调用原测试的键盘辅助函数，再释放读取 | exit 1；按钮禁用时辅助函数已返回，读取后仍无批次标识 |
| 受控浏览器 GREEN | 相同 UI、依赖和文件，调用修改后的辅助函数并释放读取 | exit 0；产生真实批次预览 |
| 安装 | `pnpm install --frozen-lockfile --prefer-offline --package-import-method=hardlink` | exit 0；独立依赖目录，共享 store 硬链接 |
| 前端类型 | `vue-tsc --noEmit` | exit 0 |
| E2E 严格类型 | `tsc --ignoreConfig --noEmit --strict --target ES2022 --module ESNext --moduleResolution Bundler --types node --skipLibCheck e2e/v0.75.2-bulk-error-feedback.spec.ts` | exit 0 |
| 全量 lint | `eslint .` | exit 0；保留 7 项既有 fixture warnings |
| 相关单元回归 | `vitest run src/features/bulk-create --maxWorkers=2` | exit 0；26 个文件、550 项通过 |
| 前端构建 | discovery 生成、`vue-tsc --noEmit`、`vite build --outDir ../.tmp/pr521-evidence/product/web` | exit 0；1,360 modules，无大分块告警；自定义输出目录产生未自动清空提示 |
| 本文件 E2E | `pnpm test:e2e e2e/v0.75.2-bulk-error-feedback.spec.ts --workers=4 --output=../.tmp/pr521-evidence/test-results --reporter=line` | exit 0；8 项真实业务、2 项本地校验和初始化共 11 项通过，1.2 分钟 |

受控 RED/GREEN 探针只 mock 读取 API，不写业务数据，用于证明激活竞态；它不替代真实后端 E2E。真实 E2E 使用 `MOEURL_E2E_WORKERS=4`、应用起始端口 `18280`、OIDC 起始端口 `19290`、Compose 前缀 `moeurl-e2e-pr521-readiness`。四套独立数据库均完成初始化；由于只运行一个串行 spec，Playwright 实际调度 1 个 worker。没有将命令拆成四个任务。

局部运行镜像复用已缓存的运行时，覆盖当前源码经 Go `1.26.12`、`CGO_ENABLED=0 GOOS=linux GOARCH=amd64` 构建的二进制、当前 migration、entrypoint 和本次新依赖前端产物。镜像 ID 为 `sha256:8e3d348560d26bdd5f58a6ac631ac77b8eee6adab6a084de633f472e46242051`；这不代表标准 Dockerfile 的目标 CI 镜像通过。Go 二进制 SHA-256 为 `7B58BFC8E298DF771232B571A2D8AEA7D92B393F603825D9DB3CE99DA3287081`。四套本次容器、卷和网络已由全局 teardown 删除。

原始失败日志、选择读取的 CI 附件、探针、准确命令和退出码、静态检查及 E2E 日志保存在维护工作树的 `.tmp/pr521-evidence/`。TypeScript 6 CLI 的两次调用准备错误及一次本地 Docker `FROM` 引用准备错误均保留原日志，最终通过分别以 `e2e-typecheck-v3.log` 和 `local-runtime-image-v2.log` 为准。构建生成的三份公开发现文件已恢复，未提交生成漂移。

## 证据边界

全 13 个受控 `.tmp` 根盘点后，按实际增量预留并通过预算门禁；CI 附件使用 HTTP Range 选择读取，未保存整个 166 MB ZIP。没有删除既有缓存、失败证据或恢复归档。

受测 E2E 源文件 SHA-256 为 `A45830C09C21DA170C8CE4374402EA59D88E9EDDBCE3FD52F5D522EC2AEB8D04`，Git blob 为 `17318aad5d978e27cb60ae16a819372a2fcb7ce1`。本记录仅证明上述本地输入和局部环境。当前维护提交的完整目标 CI、原 PR 检查恢复、独立复审与远端集成结果须分别核验；未执行正式发布或部署。既有 `finally` 清理在整体超时时可能遮盖首错的问题没有在本次扩展修改。
