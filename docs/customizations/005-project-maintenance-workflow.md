# 005-project-maintenance-workflow

适配上游基线：`7c28993f6bd9e92616f3f578212577f8b7c40b45`。

## 1. 背景

当前项目除了业务二开外，还维护了一组项目级工程化差异，用于稳定同步上游、验证本地补丁、保留本地构建和回归测试流程。

这些差异不属于单个业务接口，但属于“当前项目基准 + 本地补丁 = 当前现状代码”的必要组成部分，因此单独登记为项目维护补丁。

## 2. 目标

- 保留本地上游同步脚本和 GitHub Actions。
- 保留二开补丁校验脚本。
- 保留本地 README / AGENTS / makefile 中的项目维护说明。
- 保留 multipart 请求体回归修复及测试。
- 固定 classic 前端的 `date-fns` 兼容依赖，保证干净安装可构建。
- 为 Paseo worktree 配置 Go 与 Bun 依赖安装命令，保证新工作区自动完成项目依赖准备。
- 将补丁验证提升为“重放结果一致 + 双前端构建 + Go 编译 + 9 组回归”。
- 避免这些维护性差异散落在工作区、无法通过补丁重放。

不解决：

- 不改变业务接口行为。
- 不新增新的上游同步策略。
- 不替代 `001-009` 的业务补丁文档。

## 3. 影响范围

- `.github/workflows/docker-image-manual-ghcr.yml`
  - 在当前仓库 `main` 更新时自动构建 GHCR Docker 镜像，同时保留手动触发；固定从完整提交 SHA 构建并更新 `latest`。
  - 非 `main` workflow 上下文直接失败；发布前运行 API Key 自助兑换回归，避免上游标签或缺失核心定制的提交覆盖生产镜像。
  - 发布串行执行，避免多个多架构 manifest 交错覆盖 `latest`。
- `.github/workflows/sync-upstream.yml`
  - 保留上游同步 workflow。
  - workflow 运行时先暂存 `patches/` 和 `docs/customizations/`，再从 `upstream/<branch>` 创建同步分支、应用补丁并恢复登记文件。
  - 安装 Go 与 Bun 后，以本次上游提交作为 `PATCH_BASE_REF` 执行完整补丁验证。
- `.github/workflows/electron-build.yml`
  - 移除与当前部署链路无关的 Electron 桌面应用构建 workflow，避免误触发非 Docker 构建。
- 上游 Docker workflow
  - 目标上游已经通过 `docker-build.yml` 和 `docker-image-branch.yml` 提供原生 amd64/arm64 多架构构建；旧的独立 alpha/arm64 workflow 不再恢复。
- `.gitignore`
  - 保留本地生成物忽略规则，包含 `.tmp-newapi-verify`、Playwright CLI 与 gstack 目录、`meituapi/`、本地 API 参考文件和 Nginx 排障文档等验证/素材产物。
- `AGENTS.md`
  - 本项目仅要求 SQLite 和 PostgreSQL 兼容。开发、迁移、审查和验收均不安排 MySQL 验证。
  - 保留[验证基线规则](../../AGENTS.md#verification-baselines)。日常核对使用改动前的项目快照，补丁增量验证复用未变化的前序补丁。完整重放仍从锁定上游开始。
- `README.md` / `README.zh_CN.md`
  - 保留本地维护说明入口。
- `makefile`
  - 保留 `verify-patches` 等本地维护命令。
- `paseo.json`
  - 新 worktree 创建后依次执行 `go mod download` 和 `bun install --cwd web --frozen-lockfile`。
  - 复用仓库根目录的 `go.mod` 与 `web/bun.lock`，不安装独立 Electron 打包依赖，也不自动启动或共享数据库服务。
- `relay/common/relay_utils.go`
  - 保留 multipart 请求体处理回归修复。
- `relay/common/relay_utils_test.go`
  - 覆盖 multipart 请求体回归测试。
- `scripts/sync_upstream_local.sh`
  - 本地上游同步脚本。
- `scripts/verify_patches.sh`
  - 校验文档与补丁配对、补丁顺序应用和 patch 所属文件最终一致性。
  - 在临时重放树中执行 Bun 干净安装、共享锁屏与 default 缓存保留测试、default/classic 构建、Go 全量编译和定制定向测试，包括 token 日志负数页大小回归。
  - 从 023 起，两套前端依次构建，以降低内存峰值。Go 编译等待两套产物完成，之后按互不重叠的 Go package 并行执行定向测试。
- `web/classic/package.json` / `web/bun.lock`
  - classic 显式固定 `date-fns@2.30.0` 与 `date-fns-tz@1.3.8`，避免 Bun workspace 把旧版 `date-fns-tz` 提升后错误解析到 default 使用的 `date-fns@4`。
- `tools/skills/newapi-upstream-sync/SKILL.md`
  - 本地上游同步 skill 说明。

## 4. 风险点

- 该补丁覆盖项目维护文件，后续上游同步时容易与 CI、README、构建脚本变更冲突。
- GHCR 手动构建只允许发布当前仓库 `main`；需要验证其他 ref 时应使用不更新生产 `latest` 的独立流程，不能放宽此工作流。
- `scripts/verify_patches.sh` 默认基准锁定为当前项目使用的原版 new-api commit，切换上游基准时需显式设置 `PATCH_BASE_REF`。
- patch 重放树必须与当前集成树中的所有 patch 所属文件逐字一致；新增源文件遗漏会直接失败。
- Go 主程序通过 `embed` 依赖两套前端产物，因此验证顺序必须先构建前端，再执行 `go build ./...`。
- 并行回归不得让两个 `go test` 进程同时执行同一 package；新增定制测试时必须合并到现有 package 分组或重新划分互斥分组。
- multipart 回归修复位于通用 relay 工具函数，需避免影响非 multipart 请求体处理。
- GitHub Actions 上游同步 workflow 依赖当前分支的 `patches/*.patch` 作为临时补丁源；同步分支切到 upstream 后，不能再从工作区 `patches/` 读取补丁。
- Paseo setup 只负责项目依赖，宿主机仍需预装 `go` 与 `bun`；任一命令失败时 Paseo 会保留失败状态并停止后续准备。

## 5. 测试方案

日常验证按[补丁基线选择](../../patches/README.md#选择验证基线)检查本次差异。只改维护规则时，核对文档链接、相关补丁应用结果和规则文件内容。修改重放工具或准备合并时，执行完整验证。

```bash
node -e "JSON.parse(require('node:fs').readFileSync('paseo.json', 'utf8'))"
bun install --cwd web --frozen-lockfile
make verify-patches
```

该命令已包含 multipart、9 组定制、双前端和 Go 编译验证。每个编译或测试子命令最多运行 120 秒。验收整轮 120 秒目标时，单独运行 `timeout 120s make verify-patches`。

## 6. 升级关注点

- 上游若重构 Docker workflow，需要手动复核本地 GHCR workflow 是否仍需要保留。
- 若上游原生多架构流程被移除或不再覆盖 alpha/分支镜像，再重新评估独立 workflow；当前不维护重复的 alpha/arm64 文件。
- 上游若重新引入 Electron workflow，需要确认当前项目是否真的需要桌面应用构建；默认不保留。
- Docker workflow 中固定 SHA 的第三方 Action 需要定期复核；`cosign-installer` 应保持在支持当前 GitHub runner 和 cosign release 下载重试的版本，避免单架构签名安装失败导致多架构 manifest 不更新。
- 上游同步 workflow 若调整分支创建方式，需要确认同步分支仍基于 upstream 干净分支，而不是当前已打补丁分支。
- 上游若重构 relay request body 读取逻辑，需要重新确认 multipart 回归测试仍覆盖真实风险。
- 上游若升级 Semi UI、`date-fns-tz` 或 Bun workspace 解析行为，需要重新验证 classic/default 能在同一锁文件下干净安装并构建。
- 上游同步基准更新时，应同步更新 `scripts/verify_patches.sh` 的默认 `PATCH_BASE_REF_DEFAULT`。
