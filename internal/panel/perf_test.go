package panel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAPILayerPerformanceGuards 固化请求层的性能约束（v1.13）。
//
// 为什么需要：这些是"删掉也不会报错、只是变慢"的行为——轮询又回到每 5s 整包
// 传输 + 整表重建，肉眼只在账号多时才看得出来，回归很容易溜过 CI。
func TestAPILayerPerformanceGuards(t *testing.T) {
	js, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, want := range []struct{ needle, why string }{
		{"If-None-Match", "GET 请求必须带条件请求头，否则 304 优化无从生效"},
		{"etagCache", "ETag 缓存被删：每次轮询都重新解析整包 JSON"},
		{"__notModified", "304 标记被删：调用方无法识别数据未变，又会整块重绘"},
		{"AbortController", "请求取消被删：切走视图后旧响应仍会写 DOM"},
		{"patchAccountRows", "账号池增量渲染被删：又回到每 5s 整表 innerHTML 重建"},
		{"patchLogBox", "日志增量追加被删：500 行每 5s 全量重建"},
		{"POLL_HIDDEN_MS", "页面隐藏时的降频被删：后台标签页继续每 5s 请求"},
		{"clearTimeout(searchTimer)", "搜索防抖被删：每敲一个字符整表重排"},
	} {
		if !strings.Contains(src, want.needle) {
			t.Errorf("app.js 缺少 %q：%s", want.needle, want.why)
		}
	}
}

// TestPollingHandlersSkipOnNotModified 轮询加载器必须在 304 时提前返回。
//
// 为什么需要：304 只省传输，不省渲染——如果加载器不看 __notModified，
// 服务端省下的带宽会被浏览器侧的整表重建抵消掉（曾实测 16s 内 6 次无谓重绘）。
func TestPollingHandlersSkipOnNotModified(t *testing.T) {
	js, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(js), "\n")
	// 每个加载器函数体里必须出现 __notModified 判断。
	for _, fn := range []string{"loadOverview", "loadLogs", "loadCalls", "loadKeys", "loadUsage", "loadPackages"} {
		start := -1
		for i, l := range lines {
			if strings.HasPrefix(l, "async function "+fn+"(") {
				start = i
				break
			}
		}
		if start < 0 {
			t.Errorf("未找到 %s（签名可能已变更，需同步本测试）", fn)
			continue
		}
		found := false
		for i := start + 1; i < len(lines) && i < start+30; i++ {
			if strings.HasPrefix(lines[i], "}") { // 顶格右括号 = 函数结束
				break
			}
			if strings.Contains(lines[i], "__notModified") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s 缺少 __notModified 判断：304 后仍会整块重绘", fn)
		}
	}
}

// TestAccountTableSortableAndSelectable 账号池表头可排序、首列勾选框可见。
//
// 为什么需要：`.pool-table .mark { display: none }` 曾把勾选列整列藏掉（色条与
// 勾选共用同一个 td），全选/批量操作在界面上根本点不到——这是纯 CSS 回归，
// Go 测试与 JS 语法检查都看不见。
func TestAccountTableSortableAndSelectable(t *testing.T) {
	html, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	if n := strings.Count(page, `data-sort="`); n < 7 {
		t.Errorf("可排序表头只有 %d 列（应 ≥7）", n)
	}
	if !strings.Contains(page, `id="accSelectAll"`) {
		t.Error("index.html 缺少全选框")
	}

	css, err := os.ReadFile(filepath.Join("ui", "console.css"))
	if err != nil {
		t.Fatal(err)
	}
	style := string(css)
	if strings.Contains(style, ".pool-table .mark { display: none; }") {
		t.Error("账号池勾选列被隐藏（.pool-table .mark { display: none }）——全选/批量操作不可用")
	}
	if !strings.Contains(style, ".pool-table .mark input[type=checkbox]") {
		t.Error("console.css 缺少账号池勾选框样式（勾选列可能再次退化）")
	}
}

// TestCommandPaletteWired 命令面板的骨架与脚本必须同时存在。
func TestCommandPaletteWired(t *testing.T) {
	html, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := os.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{`id="cmdVeil"`, `id="cmdInput"`, `id="cmdList"`} {
		if !strings.Contains(string(html), id) {
			t.Errorf("index.html 缺少命令面板元素 %s", id)
		}
	}
	for _, fn := range []string{"function cmdShow", "function cmdRender", "function cmdRun"} {
		if !strings.Contains(string(js), fn) {
			t.Errorf("app.js 缺少 %s", fn)
		}
	}
}

// TestNoBackdropFilter 面板不再使用 backdrop-filter。
//
// 为什么需要：模糊背景在滚动时会持续触发合成层重绘，是低配机器/移动端掉帧的
// 主要来源之一；简约风格里它也不必要（改用不透明底色即可）。
func TestNoBackdropFilter(t *testing.T) {
	css, err := os.ReadFile(filepath.Join("ui", "console.css"))
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range strings.Split(string(css), "\n") {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") {
			continue // 注释里的提及不算
		}
		if strings.Contains(l, "backdrop-filter") {
			t.Errorf("console.css:%d 仍使用 backdrop-filter：%s", i+1, trimmed)
		}
	}
}

// TestInlineStylesConsolidated index.html 不应再有内联 <style> 块。
//
// 为什么需要：色板在内联块、布局在 console.css 时，改一个 token 要动两处，
// 且两处优先级相近、极易互相覆盖（历史上多次样式回归都源于此）。
func TestInlineStylesConsolidated(t *testing.T) {
	html, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(html), "<style") {
		t.Error("index.html 仍有内联 <style> 块：样式应统一放在 ui/console.css")
	}
	if !strings.Contains(string(html), `href="/panel/ui/console.css"`) {
		t.Error("index.html 未引用 ui/console.css")
	}
}

// TestAppJSStillParsesAfterPerfChanges 语法闸门（与 TestAppJSSyntax 同源，
// 但显式覆盖新增的请求层/渲染层代码路径）。
func TestAppJSStillParsesAfterPerfChanges(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	path, err := filepath.Abs("app.js")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "--check", path).CombinedOutput(); err != nil {
		t.Fatalf("app.js syntax error:\n%s", out)
	}
}
