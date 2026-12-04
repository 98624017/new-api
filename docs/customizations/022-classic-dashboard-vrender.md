# 022 Classic 数据看板图表初始化修复

双前端共用一次 Bun 安装时，Classic 的图表依赖可能解析到多份 VRender 0.17.17。VChart 只在其使用的实例注册浏览器画布环境，所以其他副本创建画布时会抛出 `createCanvas` 异常，导致 `/console` 显示页面渲染错误。

`web/classic/rsbuild.config.ts` 统一从 Classic 的 VChart 解析 VRender 核心和浏览器适配库，图表与主题在同一份运行时注册和读取画布环境。

## 验证

```bash
bun install --cwd web --frozen-lockfile
bun run --cwd web/classic build
make verify-patches
```

用 Classic 生产构建打开 `/console`，分别验证有统计数据的管理员和无统计数据的普通用户。切换各自可见的图表标签页和深色模式，再刷新页面，确认图表正常显示且浏览器控制台没有 `createCanvas` 异常。
