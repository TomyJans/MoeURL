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

## f175e412 的目标 CI 与第二轮审查

第一轮最终文档 head 为 `f175e41221f91e4736af14431a62ecc9f4a2b4c3`。[Check Code run 52461339760](https://github.com/TomyJans/MoeURL/actions/runs/52461339760) 中，Test、Backend Coverage、Frontend Coverage、Test Coverage、Backend Security、Build、Typecheck、Lint、Image Security 和 Compose Smoke 全部成功，CodeRabbit check 亦成功。Backend Security 使用 Go 1.26.12 执行完整 race 和 SQLC v1.30.0 生成零漂移，Backend Coverage 使用 Go 1.26.8 得到业务 coverage 100.00%，前端使用 Node.js 26.15.0、pnpm 11.5.0，300 文件、7,438 项及四项 coverage 100%。

E2E 的真实路由与清理步骤成功，但共享镜像构建访问 Alpine v3.25 的 APKINDEX 时出现 TLS 错误，apk 返回 99，完整应用 E2E 未启动。原日志保留在 `pr506-ci-e2e-attempt1.log`。单 job 重跑请求曾因同 workflow 其他 jobs 仍在运行被 GitHub 拒绝，没有实际启动重跑。随后同一 head 的新审查产生代码修复，本轮保留该网络失败归属，由新提交重新运行整轮目标 CI。

原 9 条线程已逐条回复并关闭，其中 8 条修复、1 条路由误报；两条 Additional comments 的裁决回执为[审查总结 6540789929](https://github.com/TomyJans/MoeURL/pull/506#pullrequestreview-6540789929)。[CodeRabbit review 6540851777](https://github.com/TomyJans/MoeURL/pull/506#pullrequestreview-6540851777) 与 [Codex review 6540890323](https://github.com/TomyJans/MoeURL/pull/506#pullrequestreview-6540890323) 均准确覆盖 `f175e412`，分别新增 4 条与 2 条意见。check 成功不等于这些新意见已闭环。

第二轮管理输入修复在原始 JSON 有界读取后先校验 UTF-8 与代理对。真实 RED 证明异常值原先会进入服务层，GREEN 保留合法 U+FFFD、正常代理对与字面转义文本。migration 00052 的 Up 将 `group_mapping` 加入 Provider 审计字段白名单，Down 恢复旧名单。真实 PostgreSQL 回归证明仅映射变化产生一条字段名审计、相同配置没有新日志、映射值不进入审计，并覆盖 Up／Down／Up 与安全回滚。

第二轮定向命令为 `go test ./internal/oidc ./internal/db '-run=TestHandler|TestDecodeProviderInput|TestProviderGroupMappingAudit|TestProviderAuditMutations|TestOIDCGroupMappingMigrationRollbackGuards' -count=1 "-coverprofile=<absolute>/pr506-review2-targeted.cover"`，Go 1.26.12、真实 PostgreSQL 18 下两个包分别 11.827 秒与 11.283 秒通过，`handler.go` 目标 coverage 100.00%，相关 vet 通过。完整包原始 coverage 只因定向选择为 39.5% 与 0.0%，不作为全量 coverage 结论。receipt 为 `pr506-review2-receipt.json`，profile SHA-256 为 `87B6257C4773B5E2E94348777D36D46EB23935D74AFD4F5D7792783C1F90B7D4`。

路由探针新增连续端口冲突与首端口上界处理。在分配阶段遇到 `EADDRINUSE` 或首端口大于 65532 时释放本轮全部监听并重新申请，最多 20 次。其他分配错误与 Playwright 实际测试失败继续向上报告。受控冲突和 65533 候选测试分别先 RED，修复后冲突恢复、上界恢复、非冲突错误、耗尽清理及真实四 worker／替换 worker 共 5/5 通过，ESLint 通过。运行时为 Node.js 26.3.0、pnpm 11.5.0、本机 Chrome，端口 53959 至 53962，替换 worker 4 保留槽位 0。能力表的账号与 OIDC 两行同步为当前组映射已实现，版本验收、CI、合并和发布边界分别保留。

第二轮 Codex 摘要意见通过新增只读 `oidcSupplementalGroups` 处理，按有效 Provider 来源展示自动补充组，既有 `supplementalGroups` 继续只表示手工集合，编辑器与完整集合 CAS 写入合同保持原语义。组目录新增 `oidcMappingReferenceCount`，包括已停用 Provider 和关闭映射的配置引用。删除遇到引用时返回 HTTP 200 与业务码 `300207`，页面说明引用并提供配置入口，确认按钮和处理函数共同阻止删除。SQLC 文件通过 v1.30.0 生成。

Go 1.26.12 在显式 Docker Desktop Linux npipe endpoint、`MOEURL_TEST_REQUIRE_DOCKER=1` 下执行 `go test -p=1 ./internal/user ./internal/usergroup -count=1 "-coverprofile=<absolute>/pr506-sources.cover"`，两个完整包分别 75.030 秒和 37.295 秒通过，原始 coverage 97.8% 与 88.0%，该两包现有业务目标范围的 threshold 100.00%，vet 通过。profile SHA-256 为 `2374C7A92E5474E43C63336DA12A14B3CBE3EC2ABF12FA8AE27208472993D925`。4 条既有排除仅按同一语句块平移，没有新增豁免。SQLC 重新生成后再次对全部生成 Go 文件比较路径与 SHA-256，零漂移。首次 Docker 默认探测曾报 Windows 不支持 rootless，显式使用当前已验证 endpoint 后成功，没有采用数据库 fallback。

Node.js 26.3.0、pnpm 11.5.0 下，用户页、组页、API 与既有成员编辑相关 13 文件、273 项通过。修改的用户页、组页和 user-group API 三文件 statements 493/493、branches 444/444、functions 184/184、lines 389/389，四项 coverage 100%。准确命令与 lcov 见 `pr506-sources-ui-coverage.log` 及同名目录。typecheck、改动文件 ESLint 通过，原 global coverage 阈值保持不变。新增真实浏览器断言加入既有 OIDC mapping 场景，覆盖来源摘要、手工编辑未选中自动组和停用配置的引用阻删。此阶段仅完成 Playwright `--list`、类型与 lint，实际浏览器执行交新准确 head 的标准目标 E2E。

本轮后续修复基于 `f175e412`，仅对新增变更执行相关门禁，前述 `638603ec` 的完整本地结果与 `f175e412` 的 CI 保留各自身份。两名后端 owner 与集成者分别交叉审查 SQL、数据库、前端和合同，未发现阻断项。新增 6 条意见的 GitHub 回复、关闭回执以及后续准确 head 的全部 CI 和新审查结果，继续记录于 PR #506。本文提交时不预先声明新 head 的完整 E2E 或 CI 通过。

## fcdfa1c 的目标 CI 与合同回归

第二轮修复候选为 `fcdfa1c87d4646445f57587bc26668174c4e6825`。[Check Code run 52468756465](https://github.com/TomyJans/MoeURL/actions/runs/52468756465) 的 Backend Coverage、Frontend Coverage、Test Coverage、Image Security、Typecheck、Lint、Build 和 Compose Smoke 成功。Backend Coverage 使用 Go 1.26.8 得到业务目标覆盖率 100.00%，前端使用 Node.js 26.15.0、pnpm 11.5.0，301 文件、7,446 项通过，四项 coverage 100%。Test 与 Backend Security 均因 `TestGroupDefaultDomainHTTPContract` 仍严格期望旧 8 字段组摘要而失败，不能将这两个 job 记为成功。

组摘要合同已补入 `oidcMappingReferenceCount`，保持精确 9 字段集合，逐字段断言存在、引用数 JSON 为 `0`，并保留禁止域名默认值字段泄露的断言。Windows、Go 1.26.12、Docker PostgreSQL 18 下，在 `GOTOOLCHAIN=local`、`MOEURL_TEST_REQUIRE_DOCKER=1`、`DOCKER_HOST=npipe:////./pipe/dockerDesktopLinuxEngine` 配置执行 `go test ./internal/app -run '^TestGroupDefaultDomainHTTPContract$' -count=1`，5.485 秒通过、退出码 0。日志为 `pr506-http-contract-green.log`。相似严格字段长度和用户摘要合同已检查，未发现另一处遗漏。

该候选的完整 E2E 运行 558 项，557 项通过、1 项失败，耗时 25.9 分钟。唯一失败是既有 `v0.63.0-target-host-allowlist.spec.ts` 的英文 390 px 场景，首次管理员访问配置等待 `Target URL` 输入框超时。产物已显示个人访问配置循环完成，失败快照停在全站短链列表，没有打开配置对话框。此时根因尚未确定，不能据此声明全套 E2E 通过或随意放宽断言。

当前 558 项测试清单与 CI 的完整计数、唯一失败列表已逐项口径核对，包含 `v0.7.0-oidc-login.spec.ts` 的 OIDC mapping 场景且没有跳过项。因此该场景及第二轮新增的来源摘要、手工编辑未选中自动来源组、停用 Provider 配置引用阻删断言已在真实目标 CI 通过。原日志保留于 `pr506-fcdf-e2e-failed.log`，测试清单为 `pr506-fcdf-e2e-inventory.json`。[测试产物 18124707140](https://github.com/TomyJans/MoeURL/actions/runs/52468756465/artifacts/18124707140) 为 153,290,499 bytes，下载后 SHA-256 与上传回执一致，为 `C663429FF68786F9FFA231E9AC36394584C914924BE54A20790D9CA404134ED8`。`playwright-report` 步骤因没有文件而跳过，实际上传的是 `playwright-test-results`，不能把步骤成功误写成 HTML report 已上传。

此候选的 Codex 摘要准确覆盖 `fcdfa1c`，结果为 completed、没有 findings 或 unresolved findings。CodeRabbit 首次因试用限流得到 neutral，冷却后仅请求一次复审，后续 check 成功且明确覆盖同一 SHA，没有新 actionable comments。两轮共 15 条行内线程均已逐条回复并 resolve。后续合同修复提交仍须独立等待其准确 HEAD 的全部目标 CI 与新审查，本记录不预先宣称通过。
既有 v0.63 原断言、10 秒动作时限与产品行为保持不变，仅在该文件启用失败时保留 trace，使下一轮真实运行能够提供菜单与对话框时序。该文件 ESLint 与 Playwright 测试发现通过，分别保留于 "pr506-v063-diagnostic-lint.log" 与 "pr506-v063-diagnostic-list.log"。未凭静态竞态候选推断本次根因。
