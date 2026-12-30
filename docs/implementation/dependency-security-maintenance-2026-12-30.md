# `glob` 与 `minimatch` 依赖安全维护验收

## 范围与状态

本记录对应独立维护分支 `maintenance/glob-minimatch-security-20261230`。依赖修复提交基于 `de61b74531261d328ef2b3c68f60ddb655330d26`，随后通过普通 merge 同步 `master` 提交 `577b451e10529cd23d725affd83b866da6a764ae`。本次 PR 自身仅更新 `web/pnpm-workspace.yaml` 中的定向 override，并通过 pnpm 生成 `web/pnpm-lock.yaml`。未修改产品版本范围、API、权限、数据库或运行时产品行为。同步后的本地验证不替代目标 PR CI、合并后 master CI 或发布证据。

锁文件原始依赖图中，`glob@14.0.3`、`minimatch@11.0.2` 和 `minimatch@11.0.12` 命中 OSV 公告。目标图中仅保留 `glob@14.0.6` 与 `minimatch@11.0.25`。定向 override 覆盖六条直接父路径：

- `js-beautify@2.0.3` → `glob@14.0.6`。
- `@eslint/config-array@0.23.7`、`@typescript-eslint/typescript-estree`、`editorconfig@3.0.2`、`eslint@10.17.0` 与 `glob@14.0.6` → `minimatch@11.0.25`。

此次修复依据的公告及修复版本边界如下。

| OSV 公告 | 受影响的锁文件版本 | 修复版本下界 |
| --- | --- | --- |
| GHSA-c6wh-w8c3-cv3g | `glob@14.0.3` | `14.0.6` |
| GHSA-qxr8-q827-836c | `glob@14.0.3` | `14.0.6` |
| GHSA-c859-jr93-m5j4 | `minimatch@11.0.2` | `11.0.8` |
| GHSA-cf2h-pxjq-68xw | `minimatch@11.0.2` | `11.0.7` |
| GHSA-p9q2-3w37-w9wr | `minimatch@11.0.2`、`11.0.12` | `11.0.25` |

`glob@14.0.6`、`minimatch@11.0.25` 均达到表中对应公告修复版本下界。该依赖树来自前端依赖锁文件，包含开发工具依赖；本次检查没有证明这些包在生产运行路径中可达。

## 生成与依赖解析

验证环境为 Windows，Node `26.3.0`、pnpm `11.5.0`。为固定执行入口，使用 `C:/Users/TomyJan/AppData/Local/nvm/v26.3.0/node.exe` 与 `C:/Users/TomyJan/AppData/Local/node/corepack/v1/pnpm/11.5.0/bin/pnpm.cjs`。

在 `web/` 中以 pnpm `11.5.0` 执行 `pnpm install --lockfile-only --registry=https://registry.npmjs.org`，结果退出码 `0`。随后执行 `pnpm install --frozen-lockfile`，结果退出码 `0`。版本与 importer specifier 均未改变。锁文件差异限于 `glob`、`minimatch` 及相关传递依赖 `brace-expansion`、`@isaacs/nonrecursive-glob-match`。

依赖解析检查在 `.tmp/dependency-security-20261230/verify-dependencies.py` 中完成。脚本比较基线锁文件与当前锁文件，要求 importer 和 settings 不变，限定变化包和依赖字段，并确认全树只有 `glob@14.0.6`、`minimatch@11.0.25`。该检查识别上述六条父路径并确认目标版本。

## 公告扫描

OSV 批量查询记录时间为 `2026-12-30T05:30:45Z`，覆盖当前锁文件的 408 个 npm 包版本及 `go.mod` 的 66 个 Go 模块版本，共 474 项。保存的响应包含 474 条结果且没有查询错误，命中数为 0。重新从当前依赖输入构造查询集合后，与保存的 474 项输入完全相同；当前输入文件哈希与记录的哈希一致。`glob@14.0.6` 和 `minimatch@11.0.25` 各自的 OSV 结果为空对象。

在 `web/` 中执行 `pnpm audit --audit-level=low --registry=https://registry.npmjs.org`，退出码 `0`，输出 `No known vulnerabilities found`。`pnpm why glob minimatch --depth 10` 退出码 `0`。

GitHub Dependabot canonical alert 详情未能读取，连接器拒绝了请求 URL，未取得告警 ID、状态或更新时间。因此本记录不主张 GitHub 上的五条告警已关闭，也不把 OSV 扫描结果等同于 GitHub 告警状态。

## 本地验证结果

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

同步前已有的 `git diff --check` 对两份受跟踪依赖文件的差异检查通过；同步后的 merge diff 检查将在提交前执行。

### 原始依赖提交前工作树记录

已发生的 `git diff --check` 对两份受跟踪依赖文件的差异检查通过，时间在本记录新增前；该结果只覆盖当时受跟踪的依赖改动，不代表对本次新增的未跟踪文档运行了检查。对应的 `git status --short` 快照为：

```text
 M web/pnpm-lock.yaml
 M web/pnpm-workspace.yaml
```

本记录新增后取得的状态另包含 `?? docs/implementation/dependency-security-maintenance-2026-12-30.md`。以上均为提交前工作树状态。冻结的两份依赖文件差异为 6,576 bytes，SHA-256 `8792889560968b66c62ba750b6132213d5e4be65f64e0c71165dd480596b1e77`；此标识绑定于该依赖差异，不包含本记录。

验证日志和原始扫描文件目前保留在上述 `.tmp/dependency-security-20261230/` 目录中，未纳入 Git 提交。
