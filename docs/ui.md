# 控制台界面

界面不引入 Node 构建或外部字体。配色、排版、图标和空状态插图都随 Go 二进制发布，断网时也可使用。仍支持桌面与手机、深色与浅色。

## 视觉语言（v1.13 起）

简约清晰：中性灰阶做底，强调色只用于「可交互 / 当前选中」。

- **层级靠描边，不靠阴影**：卡片是「平面 + 1px 描边」，阴影只留给浮层（弹窗、下拉、命令面板、toast）。
- **单一强调色**：蓝只表示"这里能点"或"这是当前项"，不再用渐变与插画做装饰。
- **侧栏跟随主题**：原先固定深蓝渐变，浅色主题下与内容区割裂；现在与内容区同族，只用 1px 分隔线区隔。
- **语义色克制**：成功 / 警告 / 失败只出现在状态徽标、图表与告警文本上。
- **登录页单列**：原先左半边是渐变 + 插画（占掉一半视口）；改为单列居中卡片，窄窗口下不再需要"上下布局"特判。

全部 token 定义在 `ui/console.css` 的 `:root` 与 `[data-theme="light"]`；`index.html` 不再有内联 `<style>` 块（样式历史上分散在两处，改一个 token 要动两个文件，且优先级相近极易互相覆盖）。

## 布局与交互

- **账号总览**：左卡显示未禁用账号的剩余积分、粘性会话和在途请求；右卡显示可用、冷却中、已禁用数量及占比。点击状态图例或列表筛选可按状态查看账号。
- **账号列表**：可按昵称或 UID 搜索（140ms 防抖），可叠加状态筛选；点击表头按账号 / 状态 / 积分 / 成功数 / 在途 / 用量 / 最近成功排序（升序 → 降序 → 不排序）。没有账号时显示添加入口，无搜索结果时提供"清除筛选"。
- **批量操作**：首列勾选框 + 表头全选，选中后可批量暂停 / 调优先级 / 加入分组。
- **紧凑布局**：大屏可折叠侧栏；手机上侧边栏变为抽屉。窄窗口下账号改为卡片，操作保留在同一张卡片上。卡片中保留成功/失败、在途、积分、最近成功和最近用量的请求数、Token、延迟与速率；完整字段仍可通过桌面表格查看。
- **沿用原有操作**：单账号的签到、余额、任务、禁用/解冻和移除，以及全部账号的批量操作。原有业务页面、表单和调用记录保持不变。
- **命令面板**：`Ctrl/⌘+K` 或 `/` 唤起，可跳视图、搜账号、触发常用操作；`↑↓` 选择、`Enter` 执行、`Esc` 关闭。单键快捷键：`1`–`9` 跳视图、`N` 添加账号、`R` 刷新余额、`T` 切换主题（焦点在输入框时不拦截）。

## 性能

面板是单页应用，性能靠"少传、少算、少重绘"三件事：

- **传输**：静态资源按 `Accept-Encoding` 返回预压缩体（brotli 优先，其次 gzip；`app.js` 161 KB → 54 KB），带强 ETag，内容未变回 304。轮询接口（`overview` / `logs` / `calls` / `keys` / `groups` / 任务队列）带弱 ETag 条件请求，数据没变的周期只传一个空响应。
- **渲染**：304 时跳过整块重绘；账号池按 uid 复用 `<tr>`，只有内容变化的行才替换节点（滚动位置、hover、输入焦点不受影响）；日志按环形缓冲特性增量追加、裁剪溢出行。
- **请求**：同一路径的并发 GET 去重；切走视图时取消在途请求，旧响应不再写 DOM；页面隐藏时轮询降到 60s，切回立即补一次。
- **样式**：不使用 `backdrop-filter`（模糊背景在滚动时持续触发合成层重绘），动画只用 `transform` / `opacity`。

实测（模拟 8 账号，16 秒 = 3 个轮询周期）：接口流量 561 字节、DOM 重建 0 次；改动前为每周期整包 JSON + 整表 `innerHTML` 重建。

## 文件入口

- [index.html](../internal/panel/index.html)：页面结构、图标和各业务视图；布局微调仍在这个文件中。
- [app.js](../internal/panel/app.js)：交互、筛选、排序、主题、请求层、增量渲染、命令面板和路由。
- [console.css](../internal/panel/ui/console.css)：设计 token、组件样式与响应式规则（唯一的样式来源）。
- [gateway.svg](../internal/panel/ui/gateway.svg)、[mark.svg](../internal/panel/ui/mark.svg)、[empty.svg](../internal/panel/ui/empty.svg)：矢量资源。

样式和插图通过 `/panel/ui/` 访问，直接修改文件后需重新编译。所有资源都嵌入二进制，无需单独部署。

## 回归防线

前端是 `go:embed` 的静态资源，Go 编译器不检查其内容，因此以下约束由测试固化：

- `TestAppJSSyntax` / `TestAppJSTopLevelSmoke`：语法与顶层求值（抓 TDZ / ReferenceError 类白屏）。
- `TestAPILayerPerformanceGuards`：请求层的 ETag、去重、取消、降频、防抖等"删掉只会变慢"的行为。
- `TestPollingHandlersSkipOnNotModified`：每个轮询加载器都必须在 304 时提前返回。
- `TestAccountTableSortableAndSelectable`：表头可排序、勾选列可见（曾被 `.pool-table .mark { display: none }` 整列藏掉）。
- `TestNoBackdropFilter` / `TestInlineStylesConsolidated`：样式不再使用模糊背景、不再有内联 `<style>`。
- `TestWriteJSONCachedConditional` / `TestStaticAssetCompressionAndETag`：后端条件请求与预压缩。
