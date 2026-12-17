// index.go 面板静态资源与安全响应头。
//
// 资源经 go:embed 打进二进制（随服务部署，无外部构建步骤）：
//   - index.html  页面骨架
//   - app.js      全部前端逻辑（独立文件而非内联，为了启用无需 unsafe-inline 的严格 CSP）
//   - ui/         控制台样式、图标与插图
//
// 传输优化（v1.13）：资源按需预压缩（brotli / gzip）并带强 ETag。
//   - 压缩体在首次请求时生成并常驻进程内存（一次性的 ~50ms，不拖慢启动）；
//   - Cache-Control: no-cache —— 浏览器可存但每次必须回源校验，命中 ETag 直接 304，
//     既省掉每次刷新重下 ~290KB 原文件，又保证升级二进制后前端必定更新
//     （替代原先的 no-store：那时没有 ETag，只能靠"不缓存"来避免用旧前端）。
//
// 安全头对"面板页面与全部 /panel/api/* 响应"统一生效：CSP 限制脚本只能来自本服务，
// 禁止被 iframe 嵌套（防点击劫持），禁 MIME 嗅探，并声明不泄露 Referer 出去。
package panel

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

//go:embed index.html
var indexHTML []byte

//go:embed app.js
var appJS []byte

//go:embed ui/*.css ui/*.svg
var panelUI embed.FS

// asset 一个已预压缩的静态资源（进程内缓存，按需构建）。
type asset struct {
	contentType string
	raw         []byte
	gzip        []byte
	br          []byte
	hash        string // 内容 SHA-256 前 16 字节的十六进制，作为 ETag 基础
}

var (
	assetMu    sync.Mutex
	assetCache = map[string]*asset{}
)

// loadAsset 读取并预压缩资源；未知名字返回 false。
// 压缩只在首次请求时做一次，之后常驻内存（面板资源总量 ~290KB）。
func loadAsset(name string) (*asset, bool) {
	assetMu.Lock()
	defer assetMu.Unlock()
	if a, ok := assetCache[name]; ok {
		return a, true
	}
	var raw []byte
	var ctype string
	switch name {
	case "index.html":
		raw, ctype = indexHTML, "text/html; charset=utf-8"
	case "app.js":
		raw, ctype = appJS, "text/javascript; charset=utf-8"
	default:
		// 单段通配已保证无路径分隔符；这里再挡一层，免得将来路由改动后被 "../" 穿出去。
		if name == "" || strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
			return nil, false
		}
		b, err := panelUI.ReadFile("ui/" + name)
		if err != nil {
			return nil, false
		}
		raw = b
		if strings.HasSuffix(name, ".css") {
			ctype = "text/css; charset=utf-8"
		} else {
			ctype = "image/svg+xml"
		}
	}
	sum := sha256.Sum256(raw)
	a := &asset{contentType: ctype, raw: raw, hash: hex.EncodeToString(sum[:16])}
	var buf bytes.Buffer
	if gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression); err == nil {
		_, _ = gz.Write(raw)
		_ = gz.Close()
		a.gzip = append([]byte(nil), buf.Bytes()...)
	}
	buf.Reset()
	// 质量 6：接近最高压缩率，耗时是质量 11 的零头（面板资源小，压缩比差不了多少）。
	bw := brotli.NewWriterLevel(&buf, 6)
	_, _ = bw.Write(raw)
	_ = bw.Close()
	a.br = append([]byte(nil), buf.Bytes()...)
	assetCache[name] = a
	return a, true
}

// acceptsEncoding 判断 Accept-Encoding 头是否允许某编码（q=0 视为拒绝）。
func acceptsEncoding(header, enc string) bool {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		if strings.TrimSpace(fields[0]) != enc {
			continue
		}
		for _, p := range fields[1:] {
			p = strings.TrimSpace(p)
			if strings.HasPrefix(p, "q=") {
				if q, err := strconv.ParseFloat(p[2:], 64); err == nil && q == 0 {
					return false
				}
			}
		}
		return true
	}
	return false
}

// serveAsset 输出内嵌资源：按 Accept-Encoding 选预压缩体，带强 ETag 与 304。
func serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	a, ok := loadAsset(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	enc, body := "identity", a.raw
	accept := r.Header.Get("Accept-Encoding")
	// 只在压缩体确实更小时才用压缩体（几百字节的 SVG 压缩后可能反而变大）。
	switch {
	case acceptsEncoding(accept, "br") && len(a.br) > 0 && len(a.br) < len(a.raw):
		enc, body = "br", a.br
	case acceptsEncoding(accept, "gzip") && len(a.gzip) > 0 && len(a.gzip) < len(a.raw):
		enc, body = "gzip", a.gzip
	}
	// 强 ETag 必须随表示（编码）变化，否则代理可能把 brotli 实体喂给只认 gzip 的客户端。
	etag := `"` + a.hash + `-` + enc + `"`
	w.Header().Set("Content-Type", a.contentType)
	w.Header().Set("ETag", etag)
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("Cache-Control", "no-cache")
	if enc != "identity" {
		w.Header().Set("Content-Encoding", enc)
	}
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// uiAsset serves embedded artwork and styles without a CDN or a separate build step.
func (p *Panel) uiAsset(w http.ResponseWriter, r *http.Request) {
	serveAsset(w, r, r.PathValue("asset"))
}

// csp 内容安全策略（严格版，无需 unsafe-inline）：
//   - default-src 'none'        默认全禁，逐个开口
//   - script-src 'self'         只跑同源脚本（app.js）；页面无内联事件处理器/内联脚本
//   - style-src 'self' 'unsafe-inline'
//     style 的内联是设计取舍：页面有少量 style="..." 属性（进度条宽度、表格列宽），
//     允许内联样式不会导致脚本执行；仍禁止外部样式域与 @import 外链。
//   - connect-src 'self'        前端 fetch 只能打本服务
//   - img-src 'self' data:      图标/内联图
//   - form-action 'none'        页面无表单提交目标（配置页是 JS 提交）
//   - frame-ancestors 'none'    禁止被任何站点 iframe 嵌套（点击劫持）
//   - base-uri 'none'          禁止注入 <base> 改写相对路径
const csp = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"connect-src 'self'; img-src 'self' data:; form-action 'none'; " +
	"frame-ancestors 'none'; base-uri 'none'"

// setSecurityHeaders 写入面板统一安全响应头（页面与 API 都要，API 也含 JSON 数据）。
func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("X-Content-Type-Options", "nosniff") // 禁 MIME 嗅探
	w.Header().Set("X-Frame-Options", "DENY")           // 老浏览器兜底（CSP frame-ancestors 的等价项）
	w.Header().Set("Referrer-Policy", "no-referrer")    // 不外泄面板地址给外部站点
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
}

// setNoStore 禁用浏览器缓存：index.html / app.js 是 go:embed 的静态资源，只在
// 重新编译时变化，且响应无 ETag / Last-Modified 可供校验——不禁用的话，升级
// 二进制后浏览器可能继续用旧前端（表现为「新功能不出现」，需手动强刷）。
//
// v1.13 起静态资源改走 serveAsset（带 ETag 的 no-cache 协商缓存），此函数只留给
// API 响应：JSON 由前端 app.js 自己做 If-None-Match 重验证，浏览器侧不缓存，
// 避免"切了密钥/改了数据仍在用旧响应"的跨层不一致。
func setNoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}

// index 输出面板页面（静态无秘密；数据接口 /panel/api/* 才走鉴权）。
func (p *Panel) index(w http.ResponseWriter, r *http.Request) {
	serveAsset(w, r, "index.html")
}

// appScript 输出前端逻辑（同源脚本，供 CSP script-src 'self' 加载）。
func (p *Panel) appScript(w http.ResponseWriter, r *http.Request) {
	serveAsset(w, r, "app.js")
}
