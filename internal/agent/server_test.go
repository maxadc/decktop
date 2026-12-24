// P1 remote-web-prd 验收 GWT-R1/R2/R3/R4(启动/只读闸门/安全默认/协议)。
// 约束对照: 红线3(只读 405), 红线5(回环默认/token), U17(7575), U4(no-store, –≠0)。
package agent

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	diskmon "decktop/internal/disk"
)

// --- 假帧源 -------------------------------------------------------------

type fakeFeed struct {
	full   Frame
	ch     chan Frame
	unsubs int
}

func (f *fakeFeed) FullFrame() Frame { return f.full }
func (f *fakeFeed) Subscribe() (<-chan Frame, func()) {
	if f.ch == nil {
		f.ch = make(chan Frame, 4)
	}
	return f.ch, func() { f.unsubs++ }
}

func testStatic() fs.FS {
	return fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>")}}
}

func testServer(t *testing.T, opt Options) *Server {
	t.Helper()
	srv, err := New(opt, &fakeFeed{full: Frame{Proto: Proto, HistorySize: 120,
		IntervalMS: 1000, WindowSec: 120, Host: HostInfo{OS: "linux", Arch: "amd64"}}}, testStatic())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return srv
}

// --- GWT-R1 启动约束 -----------------------------------------------------

func TestNewNonLoopbackRequiresToken(t *testing.T) {
	if _, err := New(Options{Listen: "0.0.0.0:7575"}, &fakeFeed{}, testStatic()); err == nil {
		t.Fatal("非回环无 token 应拒绝启动")
	}
	if _, err := New(Options{Listen: "0.0.0.0:7575", Token: "s3cret"}, &fakeFeed{}, testStatic()); err != nil {
		t.Fatalf("非回环带 token 应放行: %v", err)
	}
	if _, err := New(Options{Listen: "127.0.0.1:7575"}, &fakeFeed{}, testStatic()); err != nil {
		t.Fatalf("回环无 token 应放行: %v", err)
	}
	if _, err := New(Options{}, &fakeFeed{}, testStatic()); err != nil { // 空 → 默认回环
		t.Fatalf("空 listen 默认应放行: %v", err)
	}
	if DefaultListen != "127.0.0.1:7575" {
		t.Fatalf("默认端口应为 7575(U17), got %s", DefaultListen)
	}
}

func TestLoopbackHost(t *testing.T) {
	for _, h := range []string{"", "127.0.0.1:7575", "localhost:1", "[::1]:2", "127.0.0.1"} {
		if !loopbackHost(h) {
			t.Errorf("%q 应判回环", h)
		}
	}
	for _, h := range []string{"0.0.0.0:7575", "192.0.2.5:7575", "[::]:7575"} {
		if loopbackHost(h) {
			t.Errorf("%q 应判非回环", h)
		}
	}
}

// --- GWT-R2 只读闸门 -----------------------------------------------------

func TestMethodGate(t *testing.T) {
	srv := testServer(t, Options{})
	h := srv.http.Handler

	// 静态页: POST → 405 + Allow; 未知路径 → 404; HEAD → 200 无 body。
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") == "" {
		t.Fatalf("POST / 应 405+Allow, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知路径应 404, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("HEAD", "/", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD 应 200 无 body, got %d body=%d", rec.Code, rec.Body.Len())
	}
	for _, m := range []string{"PUT", "DELETE", "PATCH"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m, "/api/v1/snapshot", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /api 应 405, got %d", m, rec.Code)
		}
	}
}

// --- GWT-R3 鉴权边界 -----------------------------------------------------

func TestTokenAuth(t *testing.T) {
	srv := testServer(t, Options{Token: "tok"})
	h := srv.http.Handler

	get := func(header, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", target, nil)
		if header != "" {
			r.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	// 静态页公开(无需 header), 带 CSP。
	rec := get("", "/")
	if rec.Code != 200 || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("静态页应公开 200+CSP, got %d csp=%q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}
	// CSP: 禁内联脚本/eval(默认 'self'); style-src 放行 'unsafe-inline'(终端帧逐格内联 style, §3.12);
	// connect-src 须允许出站连远程 agent(GWT-R10) + ws/wss(终端通道)。
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "script-src 'unsafe-inline'") {
		t.Fatalf("CSP 基准不对: %q", csp)
	}
	if !strings.Contains(csp, "style-src 'self' 'unsafe-inline'") {
		t.Fatalf("CSP 缺终端内联样式许可: %q", csp)
	}
	if !strings.Contains(csp, "connect-src") || !strings.Contains(csp, "https:") || !strings.Contains(csp, "ws:") {
		t.Fatalf("CSP 缺 connect-src 出站/WS 许可: %q", csp)
	}
	// API: 无 token / 错 token / query token → 401 + no-store; 正确 → 200。
	if rec := get("", "/api/v1/snapshot"); rec.Code != 401 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("无 token 应 401+no-store, got %d", rec.Code)
	}
	if rec := get("Bearer wrong", "/api/v1/snapshot"); rec.Code != 401 {
		t.Fatalf("错 token 应 401, got %d", rec.Code)
	}
	if rec := get("", "/api/v1/snapshot?token=tok"); rec.Code != 401 {
		t.Fatalf("query token 不受支持, 应 401, got %d", rec.Code)
	}
	if rec := get("Bearer tok", "/api/v1/snapshot"); rec.Code != 200 {
		t.Fatalf("正确 token 应 200, got %d", rec.Code)
	}
}

func TestCORS(t *testing.T) {
	// 默认不放跨源。
	srv := testServer(t, Options{})
	r := httptest.NewRequest("GET", "/api/v1/snapshot", nil)
	r.Header.Set("Origin", "http://elsewhere")
	rec := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(rec, r)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("默认不应放跨源")
	}
	// 配 "*" → 放行 + 预检 204。
	srv2 := testServer(t, Options{CORSOrigins: []string{"*"}})
	r2 := httptest.NewRequest("GET", "/api/v1/snapshot", nil)
	r2.Header.Set("Origin", "http://elsewhere")
	rec2 := httptest.NewRecorder()
	srv2.http.Handler.ServeHTTP(rec2, r2)
	if rec2.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("配 * 应回 ACAO:*")
	}
	// 预检(带 Access-Control-Request-Method) → 204 + ACAO + Allow-Headers/Methods。
	rp := httptest.NewRequest("OPTIONS", "/api/v1/snapshot", nil)
	rp.Header.Set("Origin", "http://elsewhere")
	rp.Header.Set("Access-Control-Request-Method", "GET")
	rp.Header.Set("Access-Control-Request-Headers", "authorization")
	recp := httptest.NewRecorder()
	srv2.http.Handler.ServeHTTP(recp, rp)
	if recp.Code != http.StatusNoContent {
		t.Fatalf("预检应 204, got %d", recp.Code)
	}
	if recp.Header().Get("Access-Control-Allow-Origin") != "*" ||
		recp.Header().Get("Access-Control-Allow-Headers") != "Authorization" ||
		recp.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("预检头不全: ACAO=%q AllowH=%q AllowM=%q", recp.Header().Get("Access-Control-Allow-Origin"),
			recp.Header().Get("Access-Control-Allow-Headers"), recp.Header().Get("Access-Control-Allow-Methods"))
	}
	// 带 Authorization 的流请求预检也必须过(GWT-R3/R10 跨源添加)。
	rp3 := httptest.NewRequest("OPTIONS", "/api/v1/stream", nil)
	rp3.Header.Set("Origin", "http://elsewhere")
	rp3.Header.Set("Access-Control-Request-Method", "GET")
	rp3.Header.Set("Access-Control-Request-Headers", "authorization")
	recp3 := httptest.NewRecorder()
	srv2.http.Handler.ServeHTTP(recp3, rp3)
	if recp3.Code != http.StatusNoContent || recp3.Header().Get("Access-Control-Allow-Headers") != "Authorization" {
		t.Fatalf("stream 预检应 204+Allow-Headers, got %d %q", recp3.Code, recp3.Header().Get("Access-Control-Allow-Headers"))
	}
	// 未配 CORS 时预检 → 405。
	rp2 := httptest.NewRequest("OPTIONS", "/api/v1/snapshot", nil)
	rp2.Header.Set("Origin", "http://elsewhere")
	rp2.Header.Set("Access-Control-Request-Method", "GET")
	recp2 := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(recp2, rp2)
	if recp2.Code != http.StatusMethodNotAllowed {
		t.Fatalf("未配 CORS 预检应 405, got %d", recp2.Code)
	}
	// 非预检 OPTIONS(无 ACRM) → 405(只读闸门)。
	rp4 := httptest.NewRequest("OPTIONS", "/api/v1/snapshot", nil)
	rp4.Header.Set("Origin", "http://elsewhere")
	recp4 := httptest.NewRecorder()
	srv2.http.Handler.ServeHTTP(recp4, rp4)
	if recp4.Code != http.StatusMethodNotAllowed {
		t.Fatalf("非预检 OPTIONS 应 405, got %d", recp4.Code)
	}
}

// --- GWT-R4 协议 ---------------------------------------------------------

func TestSnapshotFrameFields(t *testing.T) {
	srv := testServer(t, Options{})
	rec := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/snapshot", nil))
	if rec.Code != 200 {
		t.Fatalf("应 200, got %d", rec.Code)
	}
	var f Frame
	if err := json.Unmarshal(rec.Body.Bytes(), &f); err != nil {
		t.Fatalf("JSON 解析失败: %v", err)
	}
	if f.Proto != Proto || f.IntervalMS != 1000 || f.WindowSec != 120 || f.HistorySize != 120 {
		t.Fatalf("必填字段缺失: %+v", f)
	}
	if f.Host.OS == "" || f.Host.Arch == "" {
		t.Fatal("host 信息缺失")
	}
	// NaN → null(U4): 构造带 NaN 的帧验证编码。
	fe := &fakeFeed{full: Frame{Proto: Proto, Disk: &DiskPart{Disks: []DiskW{{
		Name: "sda", RespMs: F(math.NaN()), Temp: F(math.NaN()),
		Deriv: DiskWDeriv{R5: F(math.NaN()), RPk: F(0)},
	}}}}}
	srv2, _ := New(Options{}, fe, testStatic())
	rec2 := httptest.NewRecorder()
	srv2.http.Handler.ServeHTTP(rec2, httptest.NewRequest("GET", "/api/v1/snapshot", nil))
	if !strings.Contains(rec2.Body.String(), `"resp_ms":null`) {
		t.Fatalf("NaN 应编码为 null: %s", rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), `"temp":null`) {
		t.Fatalf("NaN 字段应编码为 null: %s", rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), `"r_pk":0`) {
		t.Fatalf("0 应保留为 0(–≠0): %s", rec2.Body.String())
	}
}

func TestStreamFullThenIncremental(t *testing.T) {
	fe := &fakeFeed{full: Frame{Proto: Proto, Full: true, HistorySize: 120,
		CPU: &CPUPart{Ready: true, Hist: []float64{1, 2, 3}}}}
	srv, _ := New(Options{}, fe, testStatic())

	// 用 httptest.NewServer 起真服务以测试流式读取。
	ts := httptest.NewServer(srv.http.Handler)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	// 首帧: 全量。
	if !sc.Scan() {
		t.Fatalf("读首帧失败: %v", resp.Status)
	}
	var f1 Frame
	if err := json.Unmarshal(sc.Bytes(), &f1); err != nil || !f1.Full || f1.Proto != Proto {
		t.Fatalf("首帧应为全量 JSON: %s", sc.Text())
	}
	if len(f1.CPU.Hist) != 3 {
		t.Fatalf("首帧应含全量历史: %+v", f1.CPU)
	}
	// 推一增量帧。
	fe.ch <- Frame{Proto: Proto, Full: false, Seq: 1, CPU: &CPUPart{Hist: []float64{4}}}
	if !sc.Scan() {
		t.Fatal("读增量帧失败")
	}
	var f2 Frame
	if err := json.Unmarshal(sc.Bytes(), &f2); err != nil || f2.Full || len(f2.CPU.Hist) != 1 {
		t.Fatalf("增量帧应只带新点: %s", sc.Text())
	}
}

// muxFor 已内联到各测试; 保留占位以稳定行号。

// --- 增量差分(源侧) -----------------------------------------------------

func TestNextHistDiff(t *testing.T) {
	s := NewLocalSource(time.Second, 120)
	cur := []float64{1, 2, 3}
	if got := nextHist("k", cur, nil); len(got) != 3 { // 全量路径原样
		t.Fatalf("全量应原样: %v", got)
	}
	s.prevHistLen["k"] = 2
	got := nextHist("k", []float64{1, 2, 3, 4}, s)
	if len(got) != 2 || got[0] != 3 || got[1] != 4 {
		t.Fatalf("长度差差分错误: %v", got)
	}
	// 环形缓冲满(长度不变)→ 只取末点。
	got = nextHist("k", []float64{1, 2, 4, 5}, s)
	if len(got) != 1 || got[0] != 5 {
		t.Fatalf("满缓冲应取末 1 点: %v", got)
	}
}

func TestNextAtDiff(t *testing.T) {
	s := NewLocalSource(time.Second, 120)
	ats := []int64{100, 200, 300}
	if got := nextAt("k", ats, nil); len(got) != 3 { // 全量
		t.Fatalf("全量应原样: %v", got)
	}
	s.prevAt["k"] = 200
	got := nextAt("k", []int64{100, 200, 300, 400}, s)
	if len(got) != 2 || got[0] != 300 || got[1] != 400 {
		t.Fatalf("时刻差分错误: %v", got)
	}
	// 无新点 → nil。
	if got := nextAt("k", []int64{100, 200, 300}, s); got != nil {
		t.Fatalf("无新点应 nil: %v", got)
	}
}

func TestLocalSourceFullAndIncremental(t *testing.T) {
	s := NewLocalSource(time.Second, 120)
	now := time.Now()
	// 直接注入快照(绕过 monitor), 验证帧翻译。
	s.store(diskSnap(now, 3))
	full := s.FullFrame()
	if !full.Full || len(full.Disk.Disks) != 1 {
		t.Fatalf("全量帧错误: %+v", full)
	}
	d0 := full.Disk.Disks[0]
	if len(d0.RatePts) != 3 || len(d0.BusyHist) != 3 {
		t.Fatalf("全量应含完整序列: rates=%d busy=%d", len(d0.RatePts), len(d0.BusyHist))
	}
	// 增量: 追加一点后只带新点。
	s.store(diskSnap(now.Add(time.Second), 4))
	inc := s.buildFrame(true)
	if inc.Full {
		t.Fatal("应为增量帧")
	}
	d1 := inc.Disk.Disks[0]
	if len(d1.RatePts) != 1 || d1.RatePts[0].At != now.UnixMilli() {
		t.Fatalf("增量应只带新点: %+v", d1.RatePts)
	}
	if len(d1.BusyHist) != 1 {
		t.Fatalf("busy 增量应只带新点: %v", d1.BusyHist)
	}
	// 派生读数随行下发(红线4): 全 0 窗口 → 峰 null。
	if d1.Deriv.RPk != nil {
		t.Fatalf("全 0 IO 峰应为 null(–): %v", *d1.Deriv.RPk)
	}
}

func diskSnap(at time.Time, n int) diskmon.Snapshot {
	var rates []diskmon.RatePoint
	var hist []float64
	for i := 0; i < n; i++ {
		rates = append(rates, diskmon.RatePoint{
			At: at.Add(time.Duration(i-n) * time.Second), RBps: 0, WBps: 0})
		hist = append(hist, 1)
	}
	return diskmon.Snapshot{
		At:    at,
		Disks: []diskmon.Disk{{Name: "sda", BusyPct: 1, RBps: 0, WBps: 0, RespMs: math.NaN()}},
		Hist:  map[string][]float64{"sda": hist},
		Rates: map[string][]diskmon.RatePoint{"sda": rates},
		Ready: true,
	}
}
