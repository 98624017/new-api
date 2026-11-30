# 019-docker-build-speedup

适配上游基线：`7c28993f6bd9e92616f3f578212577f8b7c40b45`（叠加于 `005-project-maintenance-workflow` 与 `006-frontend-lock` 之上）。

## 1. 背景

在手动 GHCR 镜像发布链路（`.github/workflows/docker-image-manual-ghcr.yml`）中，实测一次常规构建耗时超过 11 分钟，主要瓶颈并非实际编译本身：

- `cache-to: type=gha,mode=max` 每次导出约 1.1GB/架构的缓存层，耗时 3~5.5 分钟；且未设置 `scope` 导致 `amd64` 与 `arm64` 互相覆盖缓存索引，叠加 GHA Cache 7 天过期策略，低频发版时几乎无法命中。
- `docker/setup-buildx-action` 默认在任务结束时执行 `docker buildx rm` 清理容器，在一次性 GitHub Runner 上浪费 36~82 秒。
- `prepare` 阶段串行执行 `go test ./controller`（约 1 分 28 秒），阻塞了镜像构建启动。
- `Dockerfile` 在双架构矩阵下重复构建两套静态前端，且 `builder` 与 `builder-classic` 重复执行 `bun install`、`go build` 未挂载 BuildKit cache mount，导致无法跨构建增量编译。
- `.dockerignore` 未排除 `patches/`、`.agents/`、`.trellis/`、`scripts/`、`electron/` 等非构建目录，修改补丁或维护脚本就会导致 `COPY . .` 缓存失效。
- 内部自用镜像默认生成的 SBOM、Provenance 和 Cosign 签名额外增加约 15~20 秒耗时。

## 2. 目标

- **Workflow 提速（方案 A）**：
  - 将 GHA Cache 替换为按架构/多架构隔离的 GHCR Registry Cache（`type=registry`，`mode=max,compression=zstd,image-manifest=true,oci-mediatypes=true`），不再受 7 天自动清理限制，内网读写更快。
  - `docker/setup-buildx-action` 配置 `cleanup: false`，跳过一次性 Runner 销毁前的 `docker buildx rm`。
  - 将 `prepare` 拆分为轻量元数据准备 + 独立 `verify` job（与 `build` 并行）；`build` 先按 digest 推送无标签镜像，待 `verify` 与 `build` 均成功后由 `publish` job 统一打上版本 tag 和 `latest`，兼顾并行提速与发布门禁。
  - 新增 `arch` 手动输入选项（`both` / `amd64` / `arm64`，默认 `both`），按需支持单架构极速构建；对齐 Action 固定 SHA 到最新稳定主版本（`checkout@v7`、`setup-buildx@v4`、`build-push@v7`、`setup-qemu@v4` 等）。
- **Dockerfile 与上下文提速（方案 B）**：
  - 前端和 Go 编译阶段使用 `FROM --platform=$BUILDPLATFORM`，合并共享 `web-deps` 阶段仅执行一次 `bun install --frozen-lockfile`，随后并行构建 `default` 与 `classic`；多架构构建时两套静态前端和 `go mod download` 均只执行一次，Go 阶段以 `CGO_ENABLED=0` 原生速度交叉编译目标架构二进制。
  - 为 `bun install`、`go mod download`、`go build` 引入 BuildKit `--mount=type=cache`（按 `${TARGETOS}-${TARGETARCH}` 隔离 Go 编译缓存），实现跨构建增量编译。
  - 扩充 `.dockerignore`，排除补丁、脚本、文档/Agent 元数据和桌面端目录，避免无关改动击穿 `COPY . .` 缓存。
- **精简非必需附加步骤（方案 C）**：
  - 在手动 GHCR workflow 中关闭 `provenance: false`、`sbom: false`，并移除 `cosign` 签名步骤。

不解决：

- 不修改上游 `docker-build.yml` 和 `docker-image-branch.yml`。
- 不改变最终运行镜像基础环境（仍为 `debian:bookworm-slim` + `ca-certificates`、`tzdata`、`libasan8`、`wget` 与 `/licenses/`）。
- 不改变 `docker-image-manual-ghcr.yml` 仅允许从 `refs/heads/main` 发布及串行并发锁的安全约束。

## 3. 影响范围

- `Dockerfile`
  - 新增 `web-deps`（`$BUILDPLATFORM`）共享前端依赖安装阶段，`builder` 与 `builder-classic` 基于 `web-deps` 并行构建。
  - `builder2` 改为 `FROM --platform=$BUILDPLATFORM`，在 `ARG TARGETOS`/`ARG TARGETARCH` 之前完成 `go mod download`、`COPY . .` 与双前端 `dist` 拷贝，仅在最终 `go build` 拆分为目标架构交叉编译。
  - 引入 `--mount=type=cache` 挂载 Bun 缓存、Go module 缓存与按目标平台隔离的 Go build 缓存。
- `.dockerignore`
  - 增加 `.agents`、`.trellis`、`makefile`、`patches`、`electron`、`scripts`、`tools`、`paseo.json`、`docker-compose*.yml`、`Dockerfile*`、`.env*`、`new-api.service`、`.tmp-*` 忽略规则；保留 `!THIRD-PARTY-LICENSES.md`。
- `.github/workflows/docker-image-manual-ghcr.yml`
  - 新增 `arch` choice 输入（`both` / `amd64` / `arm64`）。
  - 拆分为 `prepare` -> 并行 `verify` + `build` -> `publish` 四阶段。
  - `build` 改为单 Runner 多架构交叉编译（`arm64` 单架构直接使用原生 `ubuntu-24.04-arm`，仅 `both` 时按需启用 `setup-qemu-action` 供 runtime 阶段 `apt-get` 使用），采用 GHCR Registry Cache（`zstd` + `image-manifest=true`）与 `push-by-digest=true`，关闭 `sbom`/`provenance`/`cosign`，并设置 `cleanup: false`。
  - `publish` 在 `verify` 与 `build` 均成功后通过 `docker buildx imagetools create` 一次性绑定版本 tag 与 `latest`。

## 4. 风险点

- `Dockerfile` 依赖 BuildKit（Docker 23+ 默认开启，GitHub Actions Buildx 原生支持）；若在关闭 BuildKit 的旧版 `docker build` 环境下构建，`--mount=type=cache` 语法会报错。
- 当 `arch=both` 首次冷构建时，runtime 阶段的 `debian:bookworm-slim` `apt-get install` 需要 QEMU 模拟执行一次 `arm64` 层；构建完成并写入 GHCR `buildcache-multiarch` 后，后续只要 runtime 层不变即永久命中缓存，不再触发 QEMU。
- GHCR 仓库中会新增 `buildcache-multiarch`（以及按需触发单架构时的 `buildcache-amd64` / `buildcache-arm64`）缓存 tag，属于正常缓存载体，勿当作业务镜像拉取。
- 关闭 `sbom`、`provenance` 与 `cosign` 意味着手动 GHCR 镜像不再附带供应链证明与签名；如未来需要合规验证可重新开启。
- 该补丁依赖 `005`（创建 `docker-image-manual-ghcr.yml`）和 `006`（在 `Dockerfile` 加入 `web/shared`），上游若大幅重构 `Dockerfile`，同步时需优先核对本补丁。

## 5. 测试方案

最小验证命令：

```bash
python3 -c "import yaml; yaml.safe_load(open('.github/workflows/docker-image-manual-ghcr.yml'))"
DOCKER_BUILDKIT=1 docker build --target builder2 --build-arg TARGETOS=linux --build-arg TARGETARCH=amd64 .
make verify-patches
```
