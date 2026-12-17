# 预览与验证工具（开发用，不参与构建）

面板前端是 `go:embed` 的静态资源，改动后要重新编译才能在真实服务上看到效果。
这里的脚本用**真实的前端文件 + 模拟 API 数据**起一个预览服务，方便截图与回归。

## 用法

```bash
# 1) 起预览服务（真实 index.html / app.js / console.css + 模拟 API）
node .codex-preview/server.cjs 7864

# 2) 截图：名称:hash:宽:高:主题
node .codex-preview/shot.cjs .codex-preview/out accounts:#accounts:1440:900:dark mobile:#accounts:390:844:light

# 3) 性能度量（16 秒 = 3 个轮询周期：请求数 / 状态码 / 流量 / DOM 重建次数）
node .codex-preview/perf.cjs "#accounts"

# 4) 行为验证（各一个断言集）
node .codex-preview/verify-incremental.cjs   # 账号池增量渲染：只有变化的行被替换
node .codex-preview/verify-logs.cjs          # 日志增量追加 / 裁剪 / 频道切换重建
node .codex-preview/verify-sort.cjs          # 表头排序：升序 → 降序 → 不排序
node .codex-preview/verify-select.cjs        # 批量选择：勾选 / 全选 / 清除 / 重绘保持
node .codex-preview/verify-cmd.cjs           # 命令面板与快捷键
node .codex-preview/verify-uptime.cjs        # 304 下"已运行"时间仍推进

# 5) 对真实服务做原始 HTTP 验证（压缩 / ETag / 304）
node .codex-preview/raw-http.cjs 7899 "<api_key>"
```

对真实服务验证时用环境变量：

```bash
$env:BASE="http://127.0.0.1:7898/panel/"; $env:PANEL_KEY="<api_key>"; node .codex-preview/perf.cjs "#accounts"
```

## 说明

- `server.cjs` 的模拟数据是**合成样例**，不代表真实积分或账号状态。
- 需要本机有 Chrome（默认 `C:\Program Files\Google\Chrome\Application\chrome.exe`，可用 `CHROME` 环境变量覆盖）与 Node 18+（用到内置 `WebSocket`）。
- 这些文件不在 `go:embed` 范围内，不会进二进制。
