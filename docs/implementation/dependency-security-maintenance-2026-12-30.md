# `glob` 与 `minimatch` 依赖安全维护验收

## 范围与状态

本记录对应独立维护分支 `maintenance/glob-minimatch-security-20261230`。依赖修复提交基于 `de61b74531261d328ef2b3c68f60ddb655330d26`，随后通过普通 merge 同步 `master` 提交 `577b451e10529cd23d725affd83b866da6a764ae`。依赖修复部分更新 `web/pnpm-workspace.yaml` 中的定向 override，并通过 pnpm 生成 `web/pnpm-lock.yaml`。为处理交付期间的 CI 与审查意见，本 PR 另修改 E2E 诊断 helper、回归脚本、身份绑定 E2E 同步方式、后端日志测试、应用清理生命周期测试及对应 CI、package scripts 和技术文档。这些维护改动未修改产品 API、权限、数据库或运行时产品行为；master 同步带入的功能单独记录。同步后的本地验证不替代目标 PR CI、合并后 master CI 或发布证据。

锁文件原始依赖图中，`glob@14.0.3`、`minimatch@11.0.2` 和 `minimatch@11.0.12` 命中 OSV 公告。当前目标图中仅保留 `glob@14.0.8` 与 `minimatch@11.0.25`。定向 override 覆盖六条直接父路径：

- `js-beautify@2.0.3` → `glob@14.0.8`。
- `@eslint/config-array@0.23.7`、`@typescript-eslint/typescript-estree`、`editorconfig@3.0.2`、`eslint@10.17.0` 与 `glob@14.0.8` → `minimatch@11.0.25`。

此次修复依据的公告及修复版本边界如下。

| 公告 | 受影响的锁文件版本 | 修复版本下界 |
| --- | --- | --- |
| GHSA-c6wh-w8c3-cv3g | `glob@14.0.3` | `14.0.6` |
| GHSA-qxr8-q827-836c | `glob@14.0.3` | `14.0.6` |
| GHSA-hp5p-9wvv-f553 | `glob@14.0.6` | `14.0.8` |
| GHSA-c859-jr93-m5j4 | `minimatch@11.0.2` | `11.0.8` |
| GHSA-cf2h-pxjq-68xw | `minimatch@11.0.2` | `11.0.7` |
| GHSA-p9q2-3w37-w9wr | `minimatch@11.0.2`、`11.0.12` | `11.0.25` |

`glob@14.0.8`、`minimatch@11.0.25` 均达到表中对应公告修复版本下界。上游 GHSA-hp5p-9wvv-f553 公告明确受影响范围为 `>=14.0.6 <14.0.8`，修复版本为 `14.0.8`。glob 默认 bundle 内嵌的 minimatch 不能由外部 minimatch override 修补，因此同步升级 glob 本身。官方公告地址为 <https://github.com/isaacs/node-glob/security/advisories/GHSA-hp5p-9wvv-f553>，原始 HTML 已保存。该依赖树来自前端依赖锁文件，包含开发工具依赖；本次检查没有证明这些包在生产运行路径中可达。

## 首轮生成与依赖解析

验证环境为 Windows，Node `26.3.0`、pnpm `11.5.0`。为固定执行入口，使用 `C:/Users/TomyJan/AppData/Local/nvm/v26.3.0/node.exe` 与 `C:/Users/TomyJan/AppData/Local/node/corepack/v1/pnpm/11.5.0/bin/pnpm.cjs`。

在 `web/` 中以 pnpm `11.5.0` 执行 `pnpm install --lockfile-only --registry=https://registry.npmjs.org`，结果退出码 `0`。随后执行 `pnpm install --frozen-lockfile`，结果退出码 `0`。版本与 importer specifier 均未改变。锁文件差异限于 `glob`、`minimatch` 及相关传递依赖 `brace-expansion`、`@isaacs/nonrecursive-glob-match`。

依赖解析检查在 `.tmp/dependency-security-20261230/verify-dependencies.py` 中完成。脚本比较基线锁文件与当前锁文件，要求 importer 和 settings 不变，限定变化包和依赖字段，并确认全树只有 `glob@14.0.6`、`minimatch@11.0.25`。该检查识别上述六条父路径并确认目标版本。

## 首轮公告扫描

OSV 批量查询记录时间为 `2026-12-30T05:30:45Z`，覆盖首轮 `glob@14.0.6` 锁文件的 408 个 npm 包版本及 `go.mod` 的 66 个 Go 模块版本，共 474 项。保存的响应包含 474 条结果且没有查询错误，命中数为 0。该轮重新构造的查询集合与保存的 474 项输入完全相同，输入文件哈希与该轮记录一致。`glob@14.0.6` 和 `minimatch@11.0.25` 各自的 OSV 结果为空对象。这是该时刻扫描器响应的记录，未覆盖后来由官方公告确认的 GHSA-hp5p-9wvv-f553 修复边界，不能作为该公告已修复的证明。

在 `web/` 中执行 `pnpm audit --audit-level=low --registry=https://registry.npmjs.org`，退出码 `0`，输出 `No known vulnerabilities found`。`pnpm why glob minimatch --depth 10` 退出码 `0`。

GitHub Dependabot canonical alert 详情未能读取，连接器拒绝了请求 URL，未取得告警 ID、状态或更新时间。因此本记录不主张 GitHub 上的五条告警已关闭，也不把 OSV 扫描结果等同于 GitHub 告警状态。

## 首轮本地验证结果

所有以下命令均从 `web/` 执行，使用上述 Node 与 pnpm 版本。

| 命令 | 结果 |
| --- | --- |
| `pnpm install --frozen-lockfile` | 退出码 `0` |
| `pnpm lint` | 退出码 `0`；7 条既有 warning，0 error |
| `pnpm typecheck` | 退出码 `0` |
| `pnpm test` | 退出码 `0`；305 个测试文件、7,574 项通过，耗时 393.94 秒 |
| `pnpm test:coverage` | 复跑退出码 `0`；305 个测试文件、7,574 项通过；语句、分支、函数和行覆盖率均为 100%，耗时 507.22 秒。第一次运行中 QR 对话框测试有 1 项失败，独立复跑该文件 15 项通过，随后完整 coverage 复跑全部通过 |
| `pnpm build` | 退出码 `0`；Vite 生产构建完成 |
| `pnpm audit --audit-level=low --registry=https://registry.npmjs.org` | 退出码 `0`；无已知漏洞输出 |

同步后覆盖率复跑和生产构建均通过。第一次 coverage 的单项失败未在独立复跑和完整 coverage 复跑中重现。独立静态审查未发现 P1 或 P2 代码 finding。合并后 master CI 和产品发布状态需按各自准确提交及结果另行记录。

## 证据位置

原始命令日志、退出码、Registry 元数据、OSV 请求与响应及依赖核验摘要位于 `C:/Users/TomyJan/.codex/worktrees/moeurl-glob-minimatch-security/MoeURL/.tmp/dependency-security-20261230/`。主要文件包括 `lockfile-generate.log`、`frozen-install.log`、`lint.log`、`lint.exit`、`typecheck.log`、`typecheck.exit`、`test.log`、`test.exit`、`audit.log`、`pnpm-why.log`、`registry-targets.json`、`osv-after-input.json`、`osv-after-response.json` 与 `dependency-verification.json`。

## Master 同步与工作树记录

普通 merge 将 `master` 的 `577b451e10529cd23d725affd83b866da6a764ae` 引入维护分支，无冲突。该同步包含 master 上的 v0.96.0 账号身份关联功能，与本 PR 的依赖改动分开审查。全量 `pnpm test`、复跑 coverage 和 `pnpm build` 均在此同步状态上运行。

原始依赖提交前的 `git diff --check` 对当时两份受跟踪依赖文件通过。2026-12-30 在维护工作树执行 `git diff --check 5688aa6c2f5f52b022042524028d30c9d3088b10..ae79a3df29b956665621c8c8df1dfc3e9e4e46a8`，该次检查仅覆盖这两个固定提交之间的差异，退出码为 `0`，不涵盖后续提交。随后执行 `git diff --check` 检查该次尚未暂存的差异，退出码为 `0`，该结果也仅属于当时的工作树快照。后一命令输出三份既有生成文件的 LF／CRLF 转换提示，未报告空白错误。该结果不替代 CI。

### 原始依赖提交前工作树记录

已发生的 `git diff --check` 对两份受跟踪依赖文件的差异检查通过，时间在本记录新增前；该结果只覆盖当时受跟踪的依赖改动，不代表对本次新增的未跟踪文档运行了检查。对应的 `git status --short` 快照为：

```text
 M web/pnpm-lock.yaml
 M web/pnpm-workspace.yaml
```

本记录新增后取得的状态另包含 `?? docs/implementation/dependency-security-maintenance-2026-12-30.md`。以上均为提交前工作树状态。冻结的两份依赖文件差异为 6,576 bytes，SHA-256 `8792889560968b66c62ba750b6132213d5e4be65f64e0c71165dd480596b1e77`；此标识绑定于该依赖差异，不包含本记录。

验证日志和原始扫描文件目前保留在上述 `.tmp/dependency-security-20261230/` 目录中，未纳入 Git 提交。


## CI 与审查跟进

依赖修复后的准确 head `eb2c3343c0e8ddc220c5417b5939ba2572286d9a` 两轮 E2E 均为 579 passed、1 failed，分别在 v0.67 与 v0.69 配置菜单等待输入框超时。`ad1edb74` 增加有界菜单 JSON 文件落盘和真实 reporter 回归，准确 CI run `52711661791` 的 11 项 job 成功。随后 `564d277e` 按审查意见把异常身份和清理断言移入必须成功退出的独立测试；变异验证确认原探针会误放行替换异常，新探针能够检出。

`564d277e` 的 Backend Coverage 在 `TestBulkCreateHTTPOutcomes` 中误把时间戳 `2026-12-30T09:01:53.902350551Z` 的数字片段识别为 SQLSTATE 泄漏。`1d9f25b8` 只让此测试 logger 排除动态时间字段，保留业务字段与响应的全部秘密断言。使用准确时间戳先复现，再以 Go 1.26.12 运行相关 HTTP 测试 20 次通过。

`1d9f25b8` 的 run `52719558470` 其余 10 项通过，E2E 在管理员重置取消绑定 en 390 场景超时，结果为 579 passed、1 failed。artifact 没有 trace，快照处于导航 shell。真实浏览器等效 gate 探针复现默认 click 等待被测试自身阻塞的外部导航。`66d11830` 仅该场景采用 `noWaitAfter`，继续等待授权路由到达并验证双设备会话撤销及最终登录。独立增量审查通过；Node 26.3.0、单次 4 workers 配置、四套隔离 Compose 使用此前修复树应用及 OIDC 镜像时，四个语言／宽度场景与 setup 共 5/5 通过。复用镜像的本地结果不替代准确新 head CI。

`66d11830` 的 run `52726251642` 中 Test 因 Docker Hub PostgreSQL manifest 请求返回 502 而失败，E2E 为 579 passed、1 failed，失败在 v0.24 own 390 设备选项仍未完成选择时等待 records 响应。原用例本地 Compose 定向复验连同 setup 为 2/2 通过，尚未确认该历史偶发交互的根因，因此未据此修改产品代码或放宽断言。

PR #516 合并后，本维护分支通过普通 merge `d8b9b7b3395baa3b149c2380b7d3ab1589b66bde` 同步 master `5688aa6c2f5f52b022042524028d30c9d3088b10`。唯一文档冲突保留菜单诊断说明和 v0.97 契约两侧有效内容。同步后准确 CI 与合并后 master CI 继续独立核验。

提交 `ad1edb74`、`564d277e`、`1d9f25b8` 已签名。`66d11830` 实际 GPG 等待超时后按项目规则仅当次回退未签名。`d8b9b7b3` 未重新尝试签名而直接采用单提交回退，属于执行偏差，未改写已推送历史，全局签名设置未变。后续提交均先正常尝试签名。

三项本地生成差异 `web/public/llms.txt`、`web/public/robots.txt` 与 `web/public/sitemap.xml` 保留在工作树中，未纳入 PR 提交。未发布或部署。


### 域名排序提示清理

master `5688aa6c` 的 push CI run `52730265204` 中 E2E 为 579 passed、1 failed，v0.27 reconnect 1280 场景的测试通知清理在枚举按钮后，点击等待经历 outside viewport、not stable 和 detached 而超时。该源运行没有 trace，未声称逐帧复现了同一退场时序。

增加固定视口外通知按钮的真实浏览器回归后，旧清理逻辑稳定失败。修正只在测试清理 helper 中同轮调用已有 HTML button 的原生 click 关闭处理，避免等待退场通知的几何稳定性，并保留目标按钮最终为 0 的断言。排序成功／冲突提示、创建成功与真实业务动作断言均在清理之前保留，不用该 helper 替代产品关键交互。独立增量审查通过。Node 26.3.0、单次 4 workers 配置、四套 Compose 复用既有应用／OIDC 镜像时，完整 v0.27 文件含 setup 与新增回归 6/6 通过（1.8 分钟）；ESLint 和差异检查通过。准确新候选 CI 与 master push CI 另核。

### 诊断与清理回归的审查补充

针对 `f41919ce23f6a9065223826f62eb8a5b72a7de69` 的 CodeRabbit 意见，运行时探针在成功与原异常两条路径内保留真实事件数组引用，清理后独立派发全部 6 类捕获事件，并检查原数组未增长及诊断键已删除。临时删除 helper 的监听器移除调用时，探针退出 `1`，捕获数组由 6 条增至 12 条；恢复 helper 后探针退出 `0`，诊断 helper 无净变更。两个技术文档明确诊断文件尽力生成及原 500 毫秒预算内的安装、读取、写入与附件注册限制。域名排序回归增加独立于 helper 选择器的 `data-testid` 前后数量断言，防止空匹配假通过。

本轮 Node 26.3.0 下运行 `node --test scripts/e2e-menu-action-diagnostics.runtime.mjs` 及两处测试文件定向 ESLint，均退出 `0`。同前应用／OIDC 镜像、`MOEURL_E2E_PORT=18080`、`MOEURL_E2E_OIDC_PORT=29000`、`MOEURL_E2E_WORKERS=4` 与单次 `--workers=4` 配置下，完整 v0.27 spec 含 setup 共 6/6 通过，耗时 2.5 分钟，实际使用一个顺序测试 worker。四套本轮 Compose 容器已清理。独立只读增量复审通过。原始日志位于本记录证据目录下的 `listener-removal-red.log`、`listener-removal-green.log` 与 `review-domain-green.log`，浏览器输出为 `review-domain-results/`。准确候选 CI 与合并后的 master CI 仍单独核验。


### glob 14.0.8 与应用清理测试修正

准确候选 `77d7e516b9a837f91f8e755826ac8c0386e84000` 的 CI run `52741467012` 中，Test job `163235476243` 在 `TestAppNewStartsAndWaitsForAllCleanupTasks` 创建应用时报告数据库连接验证失败。日志中迁移已完成，错误正文经过既有脱敏封装，未直接报告 `DeadlineExceeded`。代码检查确认原 5 秒上下文在数据库夹具及迁移准备之前建立，夹具内部迁移没有接收该上下文，准备阶段可能耗尽生命周期窗口。

修正仅将 `testdb.ProjectMigratedDatabaseURL(t.Context(), t)` 移到原 5 秒上下文建立之前。生产 `New`、数据库夹具实现、超时值以及启动、取消和等待全部清理任务的断言均不变。数据库夹具准备成功后，以已取消上下文进入 `New` 的确定性等效探针退出 `1`，得到同样的脱敏连接失败；该探针表示窗口已经耗尽，不声称精确重现 CI 的耗时时序。恢复并应用修正后，Go `1.26.12` 下定向测试 `-count=20` 通过，耗时 12.162 秒，完整 `go test ./internal/app -count=1` 通过，耗时 114.278 秒。证据为 `test-77d7e516-ci-excerpt.log`、`cleanup-expired-context-red.log`、`cleanup-lifecycle-green.log` 与 `app-full-green.log`。

针对 glob 的 P2 审查意见，将 workspace 两处 glob 引用更新到 `14.0.8`，继续使用 pnpm `11.5.0` 执行 `pnpm install --lockfile-only --registry=https://registry.npmjs.org` 和 `pnpm install --frozen-lockfile --registry=https://registry.npmjs.org`，均退出 `0`。本轮相对 `77d7e516` 的锁文件变化只涉及 glob 版本、integrity 和父 snapshot 引用，importer 和 settings 未变，minimatch 保持 `11.0.25`。`python -X utf8 .tmp/dependency-security-20261230/verify-glob-14.0.8.py` 验证该范围与六条父路径，退出 `0`。

OSV 在 `2026-12-30T11:54:13.353181+00:00` 查询 408 个 npm 版本及 66 个 Go 模块版本，共 474 项，响应没有查询错误，命中为 0。Node `26.3.0` 下执行 `pnpm audit --audit-level=low --registry=https://registry.npmjs.org`、`pnpm lint`、`pnpm typecheck`、`pnpm build` 均退出 `0`，lint 保留 7 条既有 warning。扫描结果与上游公告边界分别核对，未据此主张 GitHub Dependabot 告警已关闭。本轮未重新运行完整前端单元或覆盖率套件，首轮结果保留为历史证据，准确新候选的 CI 另核。

本轮证据位于同一目录的 `glob-14.0.8-lockfile.log`、`glob-14.0.8-install.log`、`glob-14.0.8-verify.log`、`glob-14.0.8-audit.log`、`glob-14.0.8-lint.log`、`glob-14.0.8-typecheck.log`、`glob-14.0.8-build.log` 与 `glob-14.0.8/`。完成后两个根的临时容量盘点保存为 `glob-14.0.8-post-budget.json`，活动文件 398,401,882 bytes，所盘点两个根合计 9,943,145,265 bytes，Docker 可回收构建缓存含保守余量 6,147,777,216 bytes。此盘点不足以判断全部受控根总预算。本轮复用既有依赖与 Go 缓存，前端构建覆盖既有输出，没有新增 Compose 镜像构建。续接记录仅保留验证前预留 180 MiB 通过的概述，未保留可定位的原始快照，因此不据此计算本轮大型验证的实际增量；完成后盘点不能替代验证前证据。

随后按 `C:/Users/TomyJan/.codex/worktrees/moeurl-v098-selected-tag-merge/MoeURL/.tmp/v0.98.0-tag-merge/task4-temp-budget-v1.json` 的原 8 根清单重新只读盘点，报告为 `glob-14.0.8-eight-roots-budget.json`。8 根合计 13,327,427,475 bytes，较旧报告的 13,326,678,372 bytes 增加 749,103 bytes，均超过 12 GiB 总预算。该差额是两次全根快照之差，不单独归因于本任务。新报告预留 16 MiB 后总量为 13,344,204,691 bytes，活动与 Docker 项通过，总量项未通过。未在此结果后启动新的大型本地验证或下载 E2E artifact，后续容量恢复另留准确记录。

旧候选 `77d7e516` 的同一 run 最终 9 项 job 成功、Test 与 E2E 失败。E2E 为 580 passed、1 failed，v0.68.0 en 390px 在配置对话框等待 Target URL 超时，artifact 为 `18238394044`。该现象尚待诊断，本轮 glob 与 Go 夹具修正没有据此声称已解决该 E2E。
