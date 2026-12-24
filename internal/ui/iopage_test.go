package ui

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"

	"decktop/internal/config"
	"decktop/internal/disk"
)

func TestIOLayout(t *testing.T) {
	if c, b, tb := ioLayout(32, 2); c != 26 || b != 3 || tb != 3 {
		t.Errorf("空间充裕应 曲线26+信息带3+表格3, got %d/%d/%d", c, b, tb)
	}
	// 150×40(内容 32)曲线区 ≥10 行既有承诺(io PRD §6)不因信息带收缩:
	// 2 盘时曲线 26; 20 盘时表格让 2 行, 曲线仍 =10(与改版前逐位相同)。
	if c, _, tb := ioLayout(32, 20); c < 10 || tb != 19 {
		t.Errorf("20 盘应表格让 2 行、曲线≥10, got %d/%d", c, tb)
	}
	if c, cp, tb := ioLayout(7, 2); c != 0 || cp != 0 || tb != 3 {
		t.Errorf("空间紧凑应纯表格, got %d/%d/%d", c, cp, tb)
	}
	if _, _, tb := ioLayout(2, 10); tb != 2 {
		t.Errorf("空间不足表格应截断为 2 行, got %d", tb)
	}
	// 曲线保底 4 行, 不够继续缩表格(截断滚动是既有语义), 总高不出框
	if c, b, tb := ioLayout(8, 2); c+b+tb != 8 || c != 4 {
		t.Errorf("8 高应曲线保 4 行不出框, got %d/%d/%d", c, b, tb)
	}
	// 全表模式(用户验收 2026-12-08): 纵向空间够时表格是盘点视图应全列——
	// 8 盘 h=35(150×40 档): 放得下全表 need=9 行(表头+8 盘 → tblRows=8)
	// + 信息带 3 行 + 曲线保底 10 行, 表格不再让 2 行。
	if c, b, tb := ioLayout(35, 8); tb != 9 || b != 3 || c < 10 {
		t.Errorf("8 盘 h=35 应全表(tblRows=8)且曲线≥10, got %d/%d/%d", c, b, tb)
	}
	// 全表模式边界: h 恰好 = need+13 即进入; 少 1 行回落既有降级(表格让 2 行)。
	if c, _, tb := ioLayout(21, 7); tb != 8 || c < 10 { // need=8, h=21=8+13
		t.Errorf("边界 h=need+13 应全表, got %d/%d", c, tb)
	}
	if c, _, tb := ioLayout(20, 7); tb != 6 || c < 10 { // need=8, h=20 < need+13 → 降级(表格让 2 行)
		t.Errorf("h=need+12 应回落降级(表格让 2 行), got %d/%d", c, tb)
	}
}

// 渲染级全表模式: 150×40 内容高 35、8 盘 → 表格列出全部 8 块盘
// (tblRows=8, 用户以为"盘丢了"的 sdg/sdh 也在), 且曲线区 ≥10 行。
func TestIOPageFullTableRender(t *testing.T) {
	p := NewIOPage(config.Default())
	p.SetRect(0, 0, 148, 35)
	p.SetSnapshot(disk.Snapshot{
		Ready: true,
		Disks: []disk.Disk{
			{Name: "nvme0n1", Mount: "/"}, {Name: "nvme1n1"},
			{Name: "sda", Mount: "/mnt/models_2"}, {Name: "sdb"},
			{Name: "sdd", Mount: "/mnt/models_2"}, {Name: "sde", Mount: "/data"},
			{Name: "sdg"}, {Name: "sdh", Mount: "/mnt/models_2"},
		},
		Hist: map[string][]float64{"nvme0n1": {10, 20, 30}},
	})
	sim := newSim(t, 148, 35)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	if p.tblRows != 8 {
		t.Fatalf("全表模式应列出全部 8 块盘, tblRows=%d", p.tblRows)
	}
	txt := screenDump(sim)
	for _, name := range []string{"nvme0n1", "nvme1n1", "sda", "sdb", "sdd", "sde", "sdg", "sdh"} {
		if !strings.Contains(txt, name) {
			t.Errorf("画面缺少盘 %s:\n%s", name, txt)
		}
	}
}

func TestIOPageSelection(t *testing.T) {
	p := NewIOPage(config.Default())
	p.SetSnapshot(disk.Snapshot{Disks: []disk.Disk{{Name: "a"}, {Name: "b"}, {Name: "c"}}})
	p.MoveSel(1)
	if p.Selected() != 1 {
		t.Fatalf("应选中 1, got %d", p.Selected())
	}
	p.MoveSel(5) // 到底钳制, 不回绕
	if p.Selected() != 2 {
		t.Fatalf("下界应钳到 2, got %d", p.Selected())
	}
	p.MoveSel(-10) // 到头钳制
	if p.Selected() != 0 {
		t.Fatalf("上界应钳到 0, got %d", p.Selected())
	}
	p.Select(2)
	p.SetSnapshot(disk.Snapshot{Disks: []disk.Disk{{Name: "a"}}}) // 拔盘回落
	if p.Selected() != 0 {
		t.Fatalf("选中盘消失应回落 0, got %d", p.Selected())
	}
}

func TestIOTableLinesReady(t *testing.T) {
	ds := []disk.Disk{
		{Name: "nvme0n1", Model: "TW PRO 1TB", Mount: "/", BusyPct: 22.3, RespMs: 1.5, RBps: 0, WBps: 61.1 * 1024, Temp: 40.5},
		{Name: "sda", Model: "", Mount: "", BusyPct: 0, RespMs: math.NaN()},
	}
	lines := ioTableLines(ds, true, 100, &tableSizer{})
	if len(lines) != 3 {
		t.Fatalf("应有表头+2行, got %d", len(lines))
	}
	if !strings.Contains(lines[1], "nvme0n1 · /") || !strings.Contains(lines[1], "TW PRO 1TB") ||
		!strings.Contains(lines[1], "22%") || !strings.Contains(lines[1], "1.5") ||
		!strings.Contains(lines[1], "61.1 KB/s") || !strings.Contains(lines[1], "40.5°C") {
		t.Fatalf("行内容错误: %q", lines[1])
	}
	// 空闲盘: 响应时间必须 – (体验红线), 未挂载显示 –
	if !strings.Contains(lines[2], "sda · –") || !strings.Contains(lines[2], "–") {
		t.Fatalf("空闲盘行错误: %q", lines[2])
	}
}

func TestIOTableLinesSoftwareRAID(t *testing.T) {
	ds := []disk.Disk{
		{Name: "md0", Model: "软阵列 raid0", Mount: "/mnt/models_2", BusyPct: 22.3, RespMs: 1.5, RBps: 0, WBps: 61.1 * 1024, Temp: math.NaN()},
	}
	lines := ioTableLines(ds, true, 120, &tableSizer{})
	if len(lines) != 2 {
		t.Fatalf("应有表头+1行, got %d", len(lines))
	}
	if !strings.Contains(lines[1], "md0 · /mnt/models_2") || !strings.Contains(lines[1], "软阵列 raid0") ||
		!strings.Contains(lines[1], "22%") || !strings.Contains(lines[1], "61.1 KB/s") {
		t.Fatalf("软阵列行内容错误: %q", lines[1])
	}
	if !strings.HasSuffix(lines[1], "–") {
		t.Fatalf("软阵列无温度源应显示 –: %q", lines[1])
	}
}

func TestIOTableLinesNotReady(t *testing.T) {
	ds := []disk.Disk{{Name: "nvme0n1", Mount: "/", BusyPct: 22.3, RespMs: 1.5, RBps: 1024}}
	lines := ioTableLines(ds, false, 100, &tableSizer{})
	if strings.Contains(lines[1], "%") || strings.Contains(lines[1], "KB/s") {
		t.Fatalf("未 Ready 时数值列必须全部 –, got %q", lines[1])
	}
	if !strings.Contains(lines[1], "nvme0n1") {
		t.Fatalf("设备名应始终显示: %q", lines[1])
	}
}

func TestIOTableNarrowDropsModel(t *testing.T) {
	ds := []disk.Disk{
		{Name: "nvme0n1", Model: "TW PRO 1TB", Mount: "/", BusyPct: 22.3, RespMs: 1.5, RBps: 0, WBps: 61.1 * 1024},
	}
	j := strings.Join(ioTableLines(ds, true, 45, &tableSizer{}), "\n")
	if strings.Contains(j, "TW PRO") {
		t.Fatalf("宽度 45 放不下型号列, 应砍掉: %q", j)
	}
	for _, ln := range ioTableLines(ds, true, 30, &tableSizer{}) {
		if n := uniseg.StringWidth(ln); n > 30 {
			t.Fatalf("硬截断后仍超宽 %d: %q", n, ln)
		}
	}
}

func TestFMTHelpers(t *testing.T) {
	if got := fmtRate(0); got != "0 B/s" {
		t.Errorf("fmtRate(0) = %q", got)
	}
	if got := fmtRate(61.1 * 1024); got != "61.1 KB/s" {
		t.Errorf("fmtRate = %q", got)
	}
	if got := fmtRate(3 * 1024 * 1024); got != "3.0 MB/s" {
		t.Errorf("fmtRate = %q", got)
	}
	if got := fmtResp(math.NaN()); got != "–" {
		t.Errorf("fmtResp(NaN) = %q", got)
	}
	if got := fmtResp(8.55); got != "8.6" {
		t.Errorf("fmtResp = %q", got)
	}
}

// 绘制后点行命中: 表头返回 -1, 数据行返回盘序号。
func TestIOPageHitRow(t *testing.T) {
	p := NewIOPage(config.Default())
	p.SetRect(0, 0, 60, 20)
	p.SetSnapshot(disk.Snapshot{
		Ready: true,
		Disks: []disk.Disk{{Name: "sda", Mount: "/"}, {Name: "sdb", Mount: "/data"}},
		Hist:  map[string][]float64{"sda": {1}, "sdb": {2}},
	})
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(60, 20)
	p.Draw(sim)
	if p.tblTopY < 0 {
		t.Fatal("Draw 后应记录表格首行位置")
	}
	if got := p.HitRow(5, p.tblTopY); got != 0 {
		t.Errorf("第一数据行应命中 0, got %d", got)
	}
	if got := p.HitRow(5, p.tblTopY+1); got != 1 {
		t.Errorf("第二数据行应命中 1, got %d", got)
	}
	if got := p.HitRow(5, p.tblTopY-1); got != -1 {
		t.Errorf("表头不应命中, got %d", got)
	}
	if got := p.HitRow(200, p.tblTopY); got != -1 {
		t.Errorf("框外不应命中, got %d", got)
	}
	sim.Fini()
}

// --- 选盘信息带(io-net-readout PRD)-------------------------------------

// ioRateSnap 选盘信息带夹具。历史点钉死在 2020 年参考时刻: 若实现误用
// time.Now() 作 5s 窗锚点, 窗内一帧都没有 → 读数全 –, 下面所有数值断言
// 立即失败——这同时锁死"信息带只由快照决定"(暂停冻结快照重画数值不变)。
// 点间隔刻意非均匀(0/2/5.5/7.5/10/12s), 证明 5s 均按墙上时间不按点数。
func ioRateSnap() disk.Snapshot {
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(sec float64) time.Time { return t0.Add(time.Duration(sec * float64(time.Second))) }
	const mb = 1024.0 * 1024
	return disk.Snapshot{
		Ready: true,
		Disks: []disk.Disk{
			{Name: "nvme0n1", Model: "MODEL-A", Mount: "/data", BusyPct: 22, RespMs: 1.5, RBps: 38.2 * mb, WBps: 8.4 * mb},
			{Name: "sdb", Model: "MODEL-B", Mount: "/", BusyPct: 3, RespMs: math.NaN(), RBps: 11.1 * mb, WBps: 33.1 * mb},
		},
		Hist: map[string][]float64{"nvme0n1": {20, 22, 30}, "sdb": {1, 3, 2}},
		Rates: map[string][]disk.RatePoint{
			// 末帧 12s → 5s 窗 (7s,12s] 含 21/20/253 → 均 98.0; 全窗口峰 253。
			// 0s 处 90MB 在窗外: 窗外大帧不得进均值。
			"nvme0n1": {
				{At: at(0), RBps: 90 * mb, WBps: 1 * mb},
				{At: at(2), RBps: 10 * mb, WBps: 2 * mb},
				{At: at(5.5), RBps: 30 * mb, WBps: 3 * mb},
				{At: at(7.5), RBps: 21 * mb, WBps: 6 * mb},
				{At: at(10), RBps: 20 * mb, WBps: 6 * mb},
				{At: at(12), RBps: 253 * mb, WBps: 96 * mb},
			},
			"sdb": {
				{At: at(0), RBps: 11 * mb, WBps: 33 * mb},
				{At: at(6), RBps: 11 * mb, WBps: 33 * mb},
				{At: at(10), RBps: 22 * mb, WBps: 44 * mb},
			},
		},
	}
}

// bandLines 抽信息带读/写两行("5s均"是信息带独有 token, 表格行永不含)
// 及"读"行在画面转储里的行号(其上一行即识别行)。
func bandLines(txt string) ([]string, int) {
	var out []string
	sel := -1
	all := strings.Split(txt, "\n")
	for i, ln := range all {
		if strings.Contains(ln, "5s均") {
			if sel < 0 {
				sel = i
			}
			out = append(out, ln)
		}
	}
	return out, sel
}

// leadOf 行首空格数(= 左起列)。
func leadOf(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

// plotStartCol 从画面转储探测曲线绘图区起点列: 横轴"…0 ┼──…"的 ┼ 后第一列
// (io 页只有一张图, 取首个 ┼)。
func plotStartCol(txt string) int {
	for _, ln := range strings.Split(txt, "\n") {
		for i, r := range ln {
			if r == '┼' {
				return i + 1
			}
		}
	}
	return -1
}

func TestIOPageInfoBandDraw(t *testing.T) {
	p := NewIOPage(config.Default()) // 120×1s → 窗口 2 分钟(角标/峰标签同源)
	p.SetRect(0, 0, 148, 32)         // 150×40 终端内容区
	p.SetSnapshot(ioRateSnap())
	sim := newSim(t, 148, 32)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)

	lines, sel := bandLines(txt)
	if len(lines) != 2 {
		t.Fatalf("信息带应恰有读/写两行, got %d:\n%s", len(lines), txt)
	}
	// 表格形态(用户二调定稿): 列=方向|当前|5s均|2min峰, 列宽粘滞=本帧历史最宽,
	// 数值列右对齐——8.4 MB/s 被 38.2 MB/s 列宽右补 1 格, 峰列被 253.0 档右补 1 格
	if got := strings.TrimSpace(lines[0]); got != "读  38.2 MB/s  5s均  98.0 MB/s  2min峰  253.0 MB/s" {
		t.Errorf("读行 = %q", got)
	}
	if got := strings.TrimSpace(lines[1]); got != "写   8.4 MB/s  5s均  36.0 MB/s  2min峰   96.0 MB/s" {
		t.Errorf("写行 = %q", got)
	}
	if !strings.Contains(txt, "窗口: 最近2分钟") {
		t.Errorf("缺曲线区右上角窗口角标:\n%s", txt)
	}
	// 三行同一左起列(识别行=读行上一行), 左起列=绘图区起点: 底部横轴"0 ┼──"
	// 的 ┼ 后第一列(用户定稿 2026-12-08 左对齐, 挂曲线左端下方)
	idLine := strings.Split(txt, "\n")[sel-1]
	if !strings.Contains(idLine, "nvme0n1 · /data") || !strings.Contains(idLine, "MODEL-A") {
		t.Errorf("识别行应在读行正上方, got %q", idLine)
	}
	want := plotStartCol(txt)
	if want < 0 {
		t.Fatalf("画面里应有横轴 ┼:\n%s", txt)
	}
	if l0, l1, l2 := leadOf(lines[0]), leadOf(lines[1]), leadOf(idLine); l0 != want || l1 != want || l2 != want {
		t.Errorf("三行左起列应=绘图区起点 %d, got %d/%d/%d", want, l2, l0, l1)
	}
	if strings.Contains(txt, "NaN") {
		t.Errorf("不允许 NaN:\n%s", txt)
	}
}

func TestIOPageIdlePeakDash(t *testing.T) {
	// 窗口内从未有 IO: 当前/5s均显示测得的 0, 峰显示 –(–≠0, PRD §4 红线)
	s := ioRateSnap()
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	s.Disks[0].RBps, s.Disks[0].WBps = 0, 0
	s.Rates["nvme0n1"] = []disk.RatePoint{
		{At: t0},
		{At: t0.Add(6 * time.Second)},
		{At: t0.Add(12 * time.Second)},
	}
	p := NewIOPage(config.Default())
	p.SetRect(0, 0, 148, 32)
	p.SetSnapshot(s)
	sim := newSim(t, 148, 32)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	lines, _ := bandLines(screenDump(sim))
	if len(lines) != 2 {
		t.Fatalf("应有读写两行, got %d", len(lines))
	}
	if got := strings.TrimSpace(lines[0]); got != "读  0 B/s  5s均  0 B/s  2min峰  –" {
		t.Errorf("空闲盘读行 = %q", got)
	}
}

func TestIOPageBandNoHistoryDash(t *testing.T) {
	// 选中盘尚无差分历史(未满 2 帧): 三读数整体 –(沿用"采集中…"语义, 不显示脏 0)
	s := ioRateSnap()
	s.Rates["nvme0n1"] = nil
	p := NewIOPage(config.Default())
	p.SetRect(0, 0, 148, 32)
	p.SetSnapshot(s)
	sim := newSim(t, 148, 32)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	lines, _ := bandLines(screenDump(sim))
	if len(lines) != 2 {
		t.Fatalf("应有读写两行, got %d", len(lines))
	}
	if got := strings.TrimSpace(lines[0]); got != "读  –  5s均  –  2min峰  –" {
		t.Errorf("无历史读行 = %q", got)
	}
}

func TestIOPageBandFreezeOnPause(t *testing.T) {
	// 空格暂停时 App 只冻结快照应用、tview 照常周期重绘: 信息带是快照的
	// 纯函数(5s 窗锚定末帧采样时刻而非 time.Now), 同一冻结快照重画必须逐格相同。
	p := NewIOPage(config.Default())
	p.SetRect(0, 0, 148, 32)
	p.SetSnapshot(ioRateSnap())
	sim1 := newSim(t, 148, 32)
	defer sim1.Fini()
	p.Draw(sim1)
	sim1.Show()
	t1 := screenDump(sim1)

	sim2 := newSim(t, 148, 32)
	defer sim2.Fini()
	p.Draw(sim2)
	sim2.Show()
	if t2 := screenDump(sim2); t1 != t2 {
		t.Errorf("冻结快照重画信息带应完全一致:\n--- 第1次 ---\n%s--- 第2次 ---\n%s", t1, t2)
	}
	if !strings.Contains(t1, "5s均  98.0 MB/s") {
		t.Errorf("历史锚在 2020 年仍出真值(窗口不得依赖 time.Now):\n%s", t1)
	}
}

func TestIOPageBandSwitchSameFrame(t *testing.T) {
	p := NewIOPage(config.Default())
	p.SetRect(0, 0, 148, 32)
	p.SetSnapshot(ioRateSnap())
	sim := newSim(t, 148, 32)
	defer sim.Fini()
	p.Select(1) // ↓ 切到 sdb
	p.Draw(sim) // 同帧一次绘制
	sim.Show()
	txt := screenDump(sim)

	lines, sel := bandLines(txt)
	if len(lines) != 2 {
		t.Fatalf("应有读写两行, got %d:\n%s", len(lines), txt)
	}
	// 表格形态(同帧切盘): 读写两行整体切到 sdb 单元格, 行内零混排
	if got := strings.TrimSpace(lines[0]); got != "读  11.1 MB/s  5s均  16.5 MB/s  2min峰  22.0 MB/s" {
		t.Errorf("切盘后读行 = %q", got)
	}
	if got := strings.TrimSpace(lines[1]); got != "写  33.1 MB/s  5s均  38.5 MB/s  2min峰  44.0 MB/s" {
		t.Errorf("切盘后写行 = %q", got)
	}
	idLine := strings.Split(txt, "\n")[sel-1]
	if !strings.Contains(idLine, "sdb · /") {
		t.Errorf("识别行应同帧切到 sdb: %q", idLine)
	}
	// 上一盘读数零残留(253/98 只存在于 nvme0n1 的信息带读数)
	for _, stale := range []string{"253.0 MB/s", "98.0 MB/s"} {
		if strings.Contains(txt, stale) {
			t.Errorf("切盘后残留上一盘读数 %q:\n%s", stale, txt)
		}
	}
	if !strings.Contains(txt, "窗口: 最近2分钟") {
		t.Errorf("切盘后窗口角标应在:\n%s", txt)
	}
}

// 窄面板(信息带行可用宽 = w − 绘图区起点列)不够时整段丢行尾读数: 先丢 `2min峰`
// (渲染级: 48 列时全行 50 放不下, 峰段整段消失、无半截数字)。取名 a/b+空型号
// 只为让表格在 48 列放得下(极窄时表格整列砍光属既有 P2 行为, 与此无关)。
func TestIOPageBandNarrowDropsPeakFirst(t *testing.T) {
	base := ioRateSnap()
	const mb = 1024.0 * 1024
	s := disk.Snapshot{
		Ready: true,
		Disks: []disk.Disk{
			{Name: "a", BusyPct: 22, RespMs: 1.5, RBps: 38.2 * mb, WBps: 8.4 * mb, Temp: math.NaN()},
			{Name: "b", BusyPct: 3, RespMs: math.NaN(), RBps: 11.1 * mb, WBps: 33.1 * mb, Temp: math.NaN()},
		},
		Hist:  map[string][]float64{"a": {20, 22, 30}, "b": {1, 3, 2}},
		Rates: map[string][]disk.RatePoint{"a": base.Rates["nvme0n1"], "b": base.Rates["sdb"]},
	}
	p := NewIOPage(config.Default())
	p.SetRect(0, 0, 48, 32)
	p.SetSnapshot(s)
	sim := newSim(t, 48, 32)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	var got []string
	for _, ln := range strings.Split(screenDump(sim), "\n") {
		if t0 := strings.TrimSpace(ln); strings.HasPrefix(t0, "读  ") {
			got = append(got, t0)
		}
	}
	if len(got) != 1 || got[0] != "读  38.2 MB/s  5s均  98.0 MB/s" {
		t.Errorf("48 列时峰段应整段先丢, got %q", got)
	}
}

// 列级降级次序(单元级, 与窄屏表格既有降级互不牵连): 4 列 → 整列丢峰 → 整列丢
// 5s均; 方向标签+当前值列永不丢。语义与旧"行尾字符截断先截峰"同序, 只是升级为
// 整列丢(表格形态定稿)。
func TestIOBandDegradationOrder(t *testing.T) {
	s := ioRateSnap()
	p := NewIOPage(config.Default())
	read := func(avail int) string { return p.ioBand(s.Disks[0], s.Rates["nvme0n1"], "2min", avail)[1] }
	if got := read(60); got != "读  38.2 MB/s  5s均  98.0 MB/s  2min峰  253.0 MB/s" {
		t.Errorf("放得下应保全四列(48 列): %q", got)
	}
	if got := read(40); got != "读  38.2 MB/s  5s均  98.0 MB/s" {
		t.Errorf("avail=40 应整列先丢峰: %q", got)
	}
	if got := read(25); got != "读  38.2 MB/s" {
		t.Errorf("avail=25 应再整列丢 5s均, 保标签+当前值列: %q", got)
	}
}

// 粘滞列宽验收(tablesizer_test 模式): 先喂最宽帧预热爬坡, 次帧数值全部换小档
// (MB→KB/B, 当前/5s均/峰 三列同时缩), 信息带两行"数字变、列不动": 标签列
// ("5s均"/"2min峰")列边界与数值列**右缘**必须逐列零移动——与主表格读/写速列
// 同一纪律(单位换档宽度只爬坡一次后焊死, 禁止逐秒横移)。
func TestIOPageBandStickyCols(t *testing.T) {
	p := NewIOPage(config.Default())
	p.SetRect(0, 0, 148, 32)
	p.SetSnapshot(ioRateSnap()) // 预热帧: 峰 253.0/96.0 MB/s(历史最宽)
	wide, _ := bandDump(p)

	narrow := ioRateSnap()
	for i := range narrow.Disks {
		narrow.Disks[i].RBps, narrow.Disks[i].WBps = 1024, 1024 // 当前值 → "1.0 KB/s"
	}
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	small := []disk.RatePoint{{At: t0, RBps: 512, WBps: 512}, {At: t0.Add(2 * time.Second), RBps: 512, WBps: 512}, {At: t0.Add(4 * time.Second), RBps: 512, WBps: 512}}
	narrow.Rates = map[string][]disk.RatePoint{"nvme0n1": small, "sdb": small} // 5s均 409.6 B/s, 峰 512 B/s
	p.SetSnapshot(narrow)
	thin, txt := bandDump(p)

	if len(wide) != 2 || len(thin) != 2 {
		t.Fatalf("两帧都应有读/写两行: %d/%d\n%s", len(wide), len(thin), txt)
	}
	if !strings.Contains(thin[0], "B/s") || wide[0] == thin[0] {
		t.Errorf("次帧应真画出小档数值(列不动须建立在内容确实变了之上): %q", thin[0])
	}
	for i := range wide {
		for _, tok := range []string{"5s均", "2min峰"} {
			if c1, c2 := tokCol(wide[i], tok), tokCol(thin[i], tok); c1 != c2 || c1 < 0 {
				t.Errorf("第 %d 行 %q 标签列边界横移: 预热帧 col=%d, 次帧 col=%d\n预热: %q\n次帧: %q", i, tok, c1, c2, wide[i], thin[i])
			}
		}
		if leadOf(wide[i]) != leadOf(thin[i]) {
			t.Errorf("左起列移动: %d → %d", leadOf(wide[i]), leadOf(thin[i]))
		}
	}
}

// bandDump 当前快照画一帧, 返回信息带读/写两行(画面原文供报错)。
func bandDump(p *IOPage) ([]string, string) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		panic(err)
	}
	defer sim.Fini()
	sim.SetSize(148, 32)
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	lines, _ := bandLines(txt)
	return lines, txt
}

// tokCol token 在行内的显示列(rune 列); 不含返回 -1。
func tokCol(ln, tok string) int {
	if i := strings.Index(ln, tok); i >= 0 {
		return len([]rune(ln[:i]))
	}
	return -1
}

// --- 曲线三态轮换 + 粘滞 Y 轴(PRD io-curve-mode-prd.md, U5–U10) --------------

const mbps = 1024.0 * 1024

func rateAt(sec float64) time.Time {
	return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(sec * float64(time.Second)))
}

func TestIOCurveCycle(t *testing.T) {
	// GWT-1/2(U7): 默认活动; 循环序 活动→读→写→活动。
	p := NewIOPage(config.Default())
	if p.CurveMode() != 0 {
		t.Fatalf("默认应为活动模式, got %d", p.CurveMode())
	}
	for step, want := range []int{1, 2, 0} {
		p.CycleCurve()
		if p.CurveMode() != want {
			t.Errorf("第 %d 次 v 应到模式 %d, got %d", step+1, want, p.CurveMode())
		}
	}
}

func TestIORateStickyAxis(t *testing.T) {
	// GWT-4(U8): 轴顶=窗口峰(读 253 MB/s 档)后, 尖峰出窗也不回落——刻度焊死。
	// GWT-1(部分, U6): 模式角标挂同源单位 "曲线: 读 MB/s"。
	p := NewIOPage(config.Default())
	p.SetRect(0, 1, 148, 33)
	p.SetSnapshot(ioRateSnap())
	p.CycleCurve() // → 读
	sim := newSim(t, 148, 35)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	if !strings.Contains(txt, "曲线: 读 MB/s") {
		t.Errorf("读模式角标应挂轴单位 MB/s:\n%s", txt)
	}
	if !strings.Contains(txt, "253") {
		t.Errorf("Y 轴顶应=窗口峰 253(MB/s 档, 与读数同源):\n%s", txt)
	}
	if p.axisTop[1] != 253*mbps {
		t.Errorf("粘滞轴顶应=253MB/s, got %v", p.axisTop[1])
	}
	// 尖峰出窗: 新快照读序列全 ~5 MB/s, 轴顶必须停在 253(非新高零变化)
	s2 := ioRateSnap()
	s2.Disks[0].RBps = 5 * mbps
	s2.Rates["nvme0n1"] = []disk.RatePoint{
		{At: rateAt(20), RBps: 5 * mbps, WBps: 1 * mbps},
		{At: rateAt(21), RBps: 4.8 * mbps, WBps: 1 * mbps},
		{At: rateAt(22), RBps: 5.2 * mbps, WBps: 1 * mbps},
	}
	p.SetSnapshot(s2)
	p.Draw(sim)
	sim.Show()
	txt2 := screenDump(sim)
	if !strings.Contains(txt2, "253") {
		t.Errorf("尖峰出窗后轴顶应焊死在 253(只增不减), got:\n%s", txt2)
	}
	if strings.Contains(txt2, "5.30") || strings.Contains(txt2, " 5 ┤") {
		t.Errorf("轴不得回落到当窗小刻度:\n%s", txt2)
	}
}

func TestIORateAxisResetTriggers(t *testing.T) {
	// GWT-5(U10): 三面清零——切曲线类型 / 切盘 / 重新进页; 模式记忆跨切盘(U9)。
	p := NewIOPage(config.Default())
	p.SetRect(0, 1, 148, 33)
	p.SetSnapshot(ioRateSnap())
	sim := newSim(t, 148, 35)
	defer sim.Fini()

	p.CycleCurve() // → 读
	p.Draw(sim)
	if p.axisTop[1] != 253*mbps {
		t.Fatalf("读模式轴顶应=253MB/s, got %v", p.axisTop[1])
	}
	// (a) 切曲线类型: 写到读, 读轴清零——不得继承上一轮 253
	p.CycleCurve() // → 写(轴顶=96)
	p.Draw(sim)
	p.CycleCurve() // → 活动
	p.CycleCurve() // → 读(切换过来从头来)
	p.Draw(sim)
	if p.axisTop[1] != 253*mbps {
		t.Errorf("重入读模式应从头折叠=当窗峰 253, got %v", p.axisTop[1])
	}
	if n := p.axisTop[2]; n != 96*mbps {
		t.Errorf("写模式独立记账应=96MB/s, 不得与读互染, got %v", n)
	}
	// (b) 切盘: A 盘(nvme 读峰 253)切 B 盘(sdb 读峰 22)——B 盘轴从头来, 不被压平
	if p.CurveMode() != 1 {
		t.Fatalf("切盘前应停在读模式")
	}
	p.MoveSel(1)
	p.Draw(sim)
	if p.axisTop[1] != 22*mbps {
		t.Errorf("切盘后 sdb 轴应从头=22MB/s(不得残留 253 压平), got %v", p.axisTop[1])
	}
	if p.CurveMode() != 1 {
		t.Errorf("切盘不得改曲线模式(U9), got %d", p.CurveMode())
	}
	// (c) 重新进页: 整体清零; 模式保持
	p.PageEnter()
	if p.axisTop != [3]float64{} || p.CurveMode() != 1 {
		t.Errorf("进页应清全部粘滞轴且保留模式, axis=%v mode=%d", p.axisTop, p.CurveMode())
	}
}

func TestIORateUnitTier(t *testing.T) {
	// 轴单位与读数同源换档且只爬坡(PRD §3.3/§4): B/s 档 → 新高升 MB/s 档 → 不回退。
	p := NewIOPage(config.Default())
	p.SetRect(0, 1, 148, 33)
	s := ioRateSnap()
	s.Rates["nvme0n1"] = []disk.RatePoint{{At: rateAt(0), RBps: 500, WBps: 500}}
	p.SetSnapshot(s)
	p.CycleCurve()
	sim := newSim(t, 148, 35)
	defer sim.Fini()
	p.Draw(sim)
	if p.CurveTag() != " B/s" {
		t.Errorf("500 B/s 轴应挂 B/s 档, got %q", p.CurveTag())
	}
	s.Rates["nvme0n1"] = append(s.Rates["nvme0n1"], disk.RatePoint{At: rateAt(1), RBps: 5 * mbps, WBps: 1})
	p.SetSnapshot(s)
	p.Draw(sim)
	if p.CurveTag() != " MB/s" {
		t.Errorf("新高 5MB/s 应把轴抬到 MB/s 档, got %q", p.CurveTag())
	}
	// 小快照(当窗全小)不得把轴与单位拽回
	small := ioRateSnap()
	small.Rates["nvme0n1"] = []disk.RatePoint{{At: rateAt(2), RBps: 300, WBps: 1}}
	p.SetSnapshot(small)
	p.Draw(sim)
	if p.CurveTag() != " MB/s" || p.axisTop[1] != 5*mbps {
		t.Errorf("粘滞轴与单位只爬坡不回头, got tag=%q top=%v", p.CurveTag(), p.axisTop[1])
	}
}

func TestIORateIdleAndNoHistory(t *testing.T) {
	// GWT-9(U4)+占满改版(使用反馈 2026-12-10): 全 0 窗=完整刻度占满全区、
	// 0 线贴轴(测得的 0 非 –); 无历史=空骨架占满+采集中…压图; 全程无 NaN 不崩。
	skelRows := func(txt string) int {
		n := 0
		for _, ln := range strings.Split(txt, "\n") {
			if strings.Contains(ln, "┤") || strings.Contains(ln, "┼") {
				n++
			}
		}
		return n
	}
	p := NewIOPage(config.Default())
	p.SetRect(0, 1, 148, 33)
	s := ioRateSnap()
	s.Disks[0].RBps, s.Disks[0].WBps = 0, 0
	s.Rates["nvme0n1"] = []disk.RatePoint{{At: rateAt(0)}, {At: rateAt(6)}}
	p.SetSnapshot(s)
	p.CycleCurve()
	p.CycleCurve() // → 写
	sim := newSim(t, 148, 35)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	if strings.Contains(txt, "NaN") {
		t.Errorf("全 0 窗不允许 NaN:\n%s", txt)
	}
	if !strings.Contains(txt, "曲线: 写 B/s") {
		t.Errorf("空闲盘角标单位应 B/s:\n%s", txt)
	}
	if n := skelRows(txt); n < 10 {
		t.Errorf("全 0 窗应画完整刻度占满曲线区(≥10 刻度行), got %d:\n%s", n, txt)
	}
	// 无历史(未满 2 帧): 空骨架占满 + 采集中…, 不乱线不崩
	s2 := ioRateSnap()
	s2.Rates["nvme0n1"] = nil
	p2 := NewIOPage(config.Default())
	p2.SetRect(0, 1, 148, 33)
	p2.SetSnapshot(s2)
	p2.CycleCurve()
	sim2 := newSim(t, 148, 35)
	defer sim2.Fini()
	p2.Draw(sim2)
	sim2.Show()
	txt2 := screenDump(sim2)
	if !strings.Contains(txt2, "采集中…") {
		t.Errorf("读模式无历史应显示采集中…:\n%s", txt2)
	}
	if n := skelRows(txt2); n < 10 {
		t.Errorf("无历史应空骨架占满(≥10 刻度行), got %d:\n%s", n, txt2)
	}
	// 活动模式空态(未就绪): 同款全高框骨架(三态空态一致)
	p3 := NewIOPage(config.Default())
	p3.SetRect(0, 1, 148, 33)
	s3 := ioRateSnap()
	s3.Ready = false
	s3.Hist = nil
	p3.SetSnapshot(s3)
	sim3 := newSim(t, 148, 35)
	defer sim3.Fini()
	p3.Draw(sim3)
	sim3.Show()
	txt3 := screenDump(sim3)
	if !strings.Contains(txt3, "采集中…") || skelRows(txt3) < 10 {
		t.Errorf("活动模式空态应骨架占满+采集中…:\n%s", txt3)
	}
}

func TestIOCurveBadgePosition(t *testing.T) {
	// GWT-3(U6): 模式角标行=窗口角标行上一行, 右缘同列; 窄屏两标同进退。
	p := NewIOPage(config.Default())
	p.SetRect(0, 1, 148, 33)
	p.SetSnapshot(ioRateSnap())
	sim := newSim(t, 148, 35)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	all := strings.Split(screenDump(sim), "\n")
	mi, wi := -1, -1
	for i, ln := range all {
		if strings.Contains(ln, "曲线: 活动") {
			mi = i
		}
		if strings.Contains(ln, "窗口: 最近2分钟") {
			wi = i
		}
	}
	if mi < 0 || wi < 0 {
		t.Fatalf("两个角标都应在画面:\n%s", screenDump(sim))
	}
	// 2026-12-24 设计约定(终): 「曲线:」左上角绘图区起点(与其他页图名同侧),
	// 「窗口:」保持右上角(与 net 页一致)——两标同行、左右分列。
	runeCol := func(ln string, target rune) int {
		c := 0
		for _, r := range ln {
			if r == target {
				return c
			}
			c += max(uniseg.StringWidth(string(r)), 1)
		}
		return -1
	}
	if c1, c2 := runeCol(all[mi], '曲'), runeCol(all[wi], '窗'); c1 >= c2 {
		t.Errorf("曲线标应在左、窗口标在右: 曲=%d 窗=%d", c1, c2)
	}
	// 窄屏: 两标各自整条不出(按各自可用宽判), 永不出截半残文。
	// 14 列: 绘图区 8 列放不下模式标(10), 整宽也放不下窗口标 → 都不出。
	pn := NewIOPage(config.Default())
	pn.SetRect(0, 1, 14, 30)
	pn.SetSnapshot(ioRateSnap())
	simn := newSim(t, 14, 32)
	defer simn.Fini()
	pn.Draw(simn)
	simn.Show()
	if txt := screenDump(simn); strings.Contains(txt, "曲线:") || strings.Contains(txt, "窗口") {
		t.Errorf("14 列两角标都应整条不出:\n%s", txt)
	}
}

func TestIORateDrawFreezeOnPause(t *testing.T) {
	// GWT-10: 暂停=tview 用冻结快照反复重画——粘滞折叠幂等, 画面逐位不变。
	p := NewIOPage(config.Default())
	p.SetRect(0, 1, 148, 33)
	p.SetSnapshot(ioRateSnap())
	p.CycleCurve()
	sim := newSim(t, 148, 35)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	first, top1 := screenDump(sim), p.axisTop[1]
	p.Draw(sim)
	sim.Show()
	if screenDump(sim) != first || p.axisTop[1] != top1 {
		t.Errorf("同一冻结快照重画应逐位一致(含粘滞轴)")
	}
}

func TestIOBandHighlightByCurve(t *testing.T) {
	// §3.6(P1): 读模式读行反白/活动模式无反白; 反白=项目既有选中语言, 三行行数不变。
	runeAt := func(sim tcell.SimulationScreen, x, y int) (rune, tcell.Style) {
		cells, w, _ := sim.GetContents()
		c := cells[y*w+x]
		r := ' '
		if len(c.Runes) > 0 {
			r = c.Runes[0]
		}
		return r, c.Style
	}
	bandStyle := func(mode int) (rune, tcell.Style) {
		p := NewIOPage(config.Default())
		p.SetRect(0, 1, 148, 33)
		p.SetSnapshot(ioRateSnap())
		for i := 0; i < mode; i++ {
			p.CycleCurve()
		}
		sim := newSim(t, 148, 35)
		defer sim.Fini()
		p.Draw(sim)
		sim.Show()
		_, row := bandLines(screenDump(sim))
		if row < 0 {
			t.Fatalf("信息带读行缺失(mode=%d)", mode)
		}
		ln := strings.Split(screenDump(sim), "\n")[row]
		return runeAt(sim, leadOf(ln), row)
	}
	if r, st := bandStyle(0); r != '读' || st == tcell.StyleDefault.Reverse(true) {
		t.Errorf("活动模式读行不应反白(rune=%q)", r)
	}
	if r, st := bandStyle(1); r != '读' || st != tcell.StyleDefault.Reverse(true) {
		t.Errorf("读模式读行应反白(rune=%q)", r)
	}
}

func TestIOCaptionHasCycleHint(t *testing.T) {
	// §3.6(P1): 识别行尾 [v 轮换] 提示; 行数仍 3(信息带只 1+2 行, U2)。
	p := NewIOPage(config.Default())
	p.SetRect(0, 1, 148, 33)
	p.SetSnapshot(ioRateSnap())
	sim := newSim(t, 148, 35)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	if !strings.Contains(txt, "[v 轮换]") {
		t.Errorf("识别行应有 v 轮换提示:\n%s", txt)
	}
	lines, _ := bandLines(txt)
	if len(lines) != 2 {
		t.Errorf("信息带读数行仍须恰 2 行, got %d", len(lines))
	}
}
