// P1 remote-web-prd §3.2/§3.7/§3.9(只读协议 / 安全默认 / 端口)。
// 约束对照: 红线3(只读: 仅 GET/HEAD/OPTIONS, 其余 405), 红线5(默认回环, 非回环必须 token),
// U17(默认 7575, 占用明确报错非零退出), U4(/api 带 no-store), GWT-R1/R2/R3。
// 鉴权边界(A): `/` 与静态资源公开(不含数据); 所有 /api/* 配 token 即必须
// Authorization: Bearer(常量时间比较); 不支持 query token(B)。
package agent

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"decktop/internal/command"
)

// DefaultListen 是默认监听地址(U17: 不用 8080)。
const DefaultListen = "127.0.0.1:7575"

// Options 是 agent 服务配置(config.yml agent 节 / CLI 覆盖后)。
type Options struct {
	Listen      string   // 默认 DefaultListen
	Token       string   // 非空则 /api/* 必须携带且匹配
	CORSOrigins []string // 空=默认不放跨源; 支持 "*"
}

// Server 是只读 HTTP 服务(静态 SPA + /api/v1/snapshot + /api/v1/stream)。
type Server struct {
	opt          Options
	feed         Feed
	staticFS     fs.FS
	corsWildcard bool
	ln           net.Listener
	http         *http.Server

	// closing 是 agent 级收尾信号: Shutdown 时先关它, SSE/长请求 handler 立即返回,
	// 不依赖客户端先断开(GWT "退出时延 ≤0.5s", PRD §3.9)。
	closing   chan struct{}
	closeOnce sync.Once

	// 命令 Tab 终端(F2 §3.12): 托管的 PTY 与每 Pane 广播 hub。
	terms    []*command.Pane
	termsMu  sync.Mutex
	hubs     map[int]*termHub
	termsSet bool
}

// New 构建服务; 非回环绑定且无 token 时拒绝启动(红线5, GWT-R3)。
func New(opt Options, feed Feed, staticFS fs.FS) (*Server, error) {
	if opt.Listen == "" {
		opt.Listen = DefaultListen
	}
	if !loopbackHost(opt.Listen) && opt.Token == "" {
		return nil, fmt.Errorf("监听 %s 非回环地址, 必须配置 token(--token 或 config.yml agent.token); "+
			"仅本机查看请用 --listen %s", opt.Listen, DefaultListen)
	}
	s := &Server{opt: opt, feed: feed, staticFS: staticFS, closing: make(chan struct{})}
	for _, o := range opt.CORSOrigins {
		if o == "*" {
			s.corsWildcard = true
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/snapshot", s.methodGate(s.cors(s.noStore(s.auth(s.handleSnapshot)))))
	mux.HandleFunc("/api/v1/stream", s.methodGate(s.cors(s.noStore(s.auth(s.handleStream)))))
	mux.HandleFunc("/api/v1/commands", s.methodGate(s.cors(s.noStore(s.auth(s.handleCommands)))))
	// 终端 WS: 不走 Bearer auth(浏览器 WS 设不了 header), 鉴权在 handler 内经子协议校验;
	// methodGate 只放行 GET/HEAD/OPTIONS(升级请求是 GET)。
	mux.HandleFunc("/api/v1/term", s.methodGate(s.handleTerm))
	mux.HandleFunc("/", s.methodGate(s.cors(s.handleStatic)))
	s.http = &http.Server{
		Addr:              opt.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s, nil
}

// Listen 同步建立监听(端口被占等错误立即返回, 调用方非零退出)。
func (s *Server) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", s.opt.Listen)
	if err != nil {
		return nil, err
	}
	s.ln = ln
	return ln, nil
}

// Serve 在已建立的监听上服务(阻塞); 也可用 ListenAndServe 一步完成。
func (s *Server) Serve(lis net.Listener) error { return s.http.Serve(lis) }

// ListenAndServe 启动监听; 端口被占等错误原样返回(调用方非零退出, 不静默换端口)。
func (s *Server) ListenAndServe() error { return s.http.ListenAndServe() }

// Shutdown 停止服务(有界时延): 先关 agent 级 closing 信号让 SSE/长请求立即收尾,
// 再给 http.Shutdown 最多 grace 时间等 handler 返回; 慢客户端仍拖住则强制 Close。
// 即使有活跃 SSE 流(浏览器开着/远程多主机连着), 总耗时 ≤ grace(默认 300ms)。
func (s *Server) Shutdown(ctx context.Context) error {
	s.closeOnce.Do(func() { close(s.closing) })
	s.closeTerms() // 终端连接立即断(不依赖客户端)
	grace, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if err := s.http.Shutdown(grace); err != nil {
		_ = s.http.Close() // 还有兜底不返回的连接: 强制断
		return err
	}
	return nil
}

// loopbackHost 判断 listen 地址是否回环("" / 127.x / ::1 / localhost)。
func loopbackHost(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		host = listen
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return host == "" || host == "localhost"
}

// --- 中间件 -------------------------------------------------------------

// methodGate 只读闸门: 仅 GET/HEAD/OPTIONS 放行, 其余 405(红线3, GWT-R2)。
func (s *Server) methodGate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			next(w, r)
		case http.MethodOptions:
			// 浏览器 CORS 预检(Origin + Access-Control-Request-Method)交 cors 层应答
			// (加 ACAO/Allow-Headers/Allow-Methods, 见 cors); 其余 OPTIONS 一律 405。
			if r.Header.Get("Origin") != "" && r.Header.Get("Access-Control-Request-Method") != "" {
				next(w, r)
				return
			}
			w.Header().Set("Allow", "GET, HEAD, OPTIONS")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		default:
			w.Header().Set("Allow", "GET, HEAD, OPTIONS")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// auth 校验 /api/* 的 Bearer token; 未配 token 时放行(回环场景)。
func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opt.Token == "" {
			next(w, r)
			return
		}
		got, ok := bearer(r.Header.Get("Authorization"))
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.opt.Token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func bearer(h string) (string, bool) {
	const p = "Bearer "
	if len(h) > len(p) && strings.EqualFold(h[:len(p)], p) {
		return strings.TrimSpace(h[len(p):]), true
	}
	return "", false
}

// noStore 给 /api 响应与 401 加 Cache-Control: no-store(§3.7)。
func (s *Server) noStore(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

// cors 按配置放跨源(默认不放; 支持 "*")。
// 预检(OPTIONS): 允许 → 204 + ACAO + Allow-Headers: Authorization + Allow-Methods;
// 未允许 → 405(不吐 CORS 头)。
func (s *Server) cors(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		allowed := origin != "" && s.corsAllowed(origin)
		if r.Method == http.MethodOptions { // 到这里的都是预检(methodGate 已滤)
			if allowed {
				s.writeACAO(w, origin)
				h := w.Header()
				h.Set("Access-Control-Allow-Headers", "Authorization")
				h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Allow", "GET, HEAD, OPTIONS")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if allowed {
			s.writeACAO(w, origin)
			w.Header().Set("Access-Control-Allow-Headers", "Authorization")
		}
		next(w, r)
	}
}

func (s *Server) writeACAO(w http.ResponseWriter, origin string) {
	h := w.Header()
	if s.corsWildcard {
		h.Set("Access-Control-Allow-Origin", "*")
	} else {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Add("Vary", "Origin")
	}
}

func (s *Server) corsAllowed(origin string) bool {
	if origin == "" || len(s.opt.CORSOrigins) == 0 {
		return false
	}
	for _, o := range s.opt.CORSOrigins {
		if o == "*" || o == origin {
			return true
		}
	}
	return false
}

// --- 端点 ---------------------------------------------------------------

// handleStatic 公开发放静态 SPA(不含任何数据; CSP 由 web 资源层/此层带头)。
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	// CSP: default-src 'self'(脚本无内联/外链); style-src 放行 'unsafe-inline' ——
	// 终端帧逐格颜色/背景必须内联 style(§3.12); connect-src 允许出站(用户输入的远程 agent,
	// GWT-R10) + ws/wss(终端通道 §3.12)。不放开 connect-src 浏览器会以 CSP 拒绝对其他 host:port 的 fetch。
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self' http: https: ws: wss:")
	fsys := http.FS(s.staticFS)
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	// 防目录穿越: fs.FS 本身已拒绝 .., 这里再兜底一次。
	if strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	f, err := fsys.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, name, time.Time{}, rs)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.Copy(w, f)
}

// handleSnapshot 单帧全量 JSON。
func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	f := s.feed.FullFrame()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(f)
}

// handleStream NDJSON 流: 先全量帧, 之后每增量帧一行(D: 每帧即心跳)。
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)

	full := s.feed.FullFrame()
	if err := enc.Encode(full); err != nil {
		return
	}
	flusher.Flush()

	ch, unsub := s.feed.Subscribe()
	defer unsub()
	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.closing: // agent 收尾: 不等客户端断开, 立即返回(退出时延 ≤0.5s)
			return
		case f, ok := <-ch:
			if !ok {
				return
			}
			if err := enc.Encode(f); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
