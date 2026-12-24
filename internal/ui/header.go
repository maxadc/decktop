package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"

	"decktop/internal/cpu"
	"decktop/internal/disk"
	"decktop/internal/gpu"
	"decktop/internal/i18n"
	"decktop/internal/mem"
	"decktop/internal/net"
)

// Header 顶部系统状态框: 第 1 行是系统概览(CPU 占用 / 内存占用 / 磁盘活动 /
// 网络上下行, 同款方块条语法), 其后每块 GPU 卡一行功率/利用率/显存。
// Driver/CUDA 是静态细节, 沉到 gpu 页(2026-12-07 约定)。无 GPU 时只余概览行。
// v1.2 §3.5: 概览行上方常驻「系统栏」: 居中 decktop 版本 ● 本机/远程地址,
// 右侧 ^B h 切换主机提示; scopeTitle 为空 = 不画。
type Header struct {
	*tview.Box
	cpu   cpu.Snapshot
	mem   mem.Snapshot
	disk  disk.Snapshot
	net   net.Snapshot
	gpu   gpu.Snapshot // 聚合行数据(每卡明细在 gpu 页)
	lines [][]Seg

	scopeTitle string // "名称 · 本机" / "名称 · 远程IP"(居中); 空 = 无作用域栏
	scopeHint  string // 右侧提示(如 "^B h 切换主机")
}

// NewHeader 创建头部控件（首帧各域均缺测, 概览行渲染 –）。
func NewHeader() *Header {
	h := &Header{Box: tview.NewBox().SetBorder(true).
		SetTitleAlign(tview.AlignCenter).SetTitle(" System ")}
	h.rebuild()
	return h
}

// ContentHeight 返回内容行数（不含边框），用于 Flex 布局。
func (h *Header) ContentHeight() int {
	n := len(h.lines)
	if h.scopeTitle != "" {
		n++
	}
	return n
}

// SetCPU / SetMEM / SetDisk / SetNET / SetGPU 逐域喂快照, 每次重建状态行。
func (h *Header) SetCPU(s cpu.Snapshot)   { h.cpu = s; h.rebuild() }
func (h *Header) SetMEM(s mem.Snapshot)   { h.mem = s; h.rebuild() }
func (h *Header) SetDisk(s disk.Snapshot) { h.disk = s; h.rebuild() }
func (h *Header) SetNET(s net.Snapshot)   { h.net = s; h.rebuild() }
func (h *Header) SetGPU(s gpu.Snapshot)   { h.gpu = s; h.rebuild() }

// SetScope 设置作用域系统栏(§3.5 v1.2; 2026-12-24 统一口径): title 居中
// (decktop 版本 ● 本机/远程地址), hint 右对齐。两者皆空 → 不画(零迁移);
// 现在常驻: 本机态默认画 "decktop <版本> ● 本机"。
func (h *Header) SetScope(title, hint string) {
	h.scopeTitle, h.scopeHint = title, hint
	h.rebuild()
}

// rebuild 行序: 系统概览行(CPU/内存/磁盘/网络) → GPU 聚合行(有 GPU 数据时)。
// 聚合行 = 全卡求和/取最大的一行( 2026-12-24: 头部对 GPU 不能失明),
// 每卡明细仍在 gpu 页选卡表。
func (h *Header) rebuild() {
	h.lines = nil
	h.lines = append(h.lines, h.systemLine())
	if h.gpu.HasData() {
		h.lines = append(h.lines, h.gpuAggLine())
	}
}

// gpuAggLine GPU 聚合行: GPU: <功率和>/<上限和>W ▓ <util最大卡>% ▓ <显存和>/<总量和>G;
// 方块条按 util 最大卡; 定宽右对齐防跳动; 缺测域显 –。
func (h *Header) gpuAggLine() []Seg {
	var pw, lim, mem, memT float64
	var util float64 = math.NaN()
	var n int
	for _, st := range h.gpu.States {
		n++
		if !nan(st.Power) {
			pw += st.Power
		}
		if l := limOf(st); l > 0 {
			lim += l
		}
		if !nan(st.MemUsed) {
			mem += st.MemUsed / 1024
		}
		if !nan(st.MemTotal) {
			memT += st.MemTotal / 1024
		}
		if !nan(st.Util) && (nan(util) || st.Util > util) {
			util = st.Util
		}
	}
	if n == 0 {
		return nil
	}
	segs := []Seg{{Text: "GPU:", Style: stBold}}
	if pw > 0 && lim > 0 {
		segs = append(segs, Seg{Text: fmt.Sprintf("%4.0fW/%4.0fW", pw, lim)})
	} else {
		segs = append(segs, Seg{Text: "         –"})
	}
	segs = append(segs, ratioSeg(pctRatio(util)))
	if nan(util) {
		segs = append(segs, Seg{Text: " –"})
	} else {
		segs = append(segs, Seg{Text: " " + fmtPct(util) + "%"})
	}
	segs = append(segs, Seg{Text: fmt.Sprintf(" %6.1fG/%6.1fG", mem, memT)})
	return segs
}

// systemLine 系统概览行: 与 GPU 行同款版式（粗体标签 + 10 格方块进度条 + 读数）;
// 网络没有 0–100 量程, 只给速率文字; 磁盘取最热盘活动%。缺测一律 – 且空条(体验红线)。
func (h *Header) systemLine() []Seg {
	segs := []Seg{{Text: "CPU:", Style: stBold}}
	segs = append(segs, ratioSeg(pctRatio(h.cpu.Usage)))
	segs = append(segs, pctSeg(h.cpu.Usage))
	segs = append(segs, sepSeg())

	usedKB := uint64(0)
	if h.mem.TotalKB > h.mem.AvailKB {
		usedKB = h.mem.TotalKB - h.mem.AvailKB
	}
	segs = append(segs, Seg{Text: i18n.T("sys.mem.label"), Style: stBold})
	segs = append(segs, ratioSeg(pctRatio(h.mem.UsedPct)))
	if nan(h.mem.UsedPct) {
		segs = append(segs, Seg{Text: " –"})
	} else {
		segs = append(segs, Seg{Text: fmt.Sprintf(" %s%% %s/%s",
			fmtPct0(h.mem.UsedPct), fmtBytesKB(usedKB), fmtBytesKB(h.mem.TotalKB))})
	}
	segs = append(segs, sepSeg())

	// 磁盘: 最热盘 BusyPct + 方块条(同 cpu 语法); 未就绪/无盘 → 空条 + –。
	segs = append(segs, Seg{Text: i18n.T("sys.disk.label"), Style: stBold})
	busy := math.NaN()
	if h.disk.Ready {
		for _, d := range h.disk.Disks {
			if math.IsNaN(busy) || d.BusyPct > busy {
				busy = d.BusyPct
			}
		}
	}
	segs = append(segs, ratioSeg(pctRatio(busy)))
	segs = append(segs, pctSeg(busy))
	segs = append(segs, sepSeg())

	segs = append(segs, Seg{Text: i18n.T("sys.net.label"), Style: stBold})
	rx, tx, ok := h.netRates()
	if ok {
		segs = append(segs, Seg{Text: fmt.Sprintf(" ↓ %s ↑ %s", fmtRate(rx), fmtRate(tx))})
	} else {
		segs = append(segs, Seg{Text: " ↓ – ↑ –"})
	}
	return segs
}

// pctRatio 百分数(0–100) → 0–1 比例, 供 ratioSeg 变色; NaN(缺测)归 0 画空条。
func pctRatio(v float64) float64 {
	if nan(v) {
		return 0
	}
	return v / 100
}

// pctSeg 读数段: NaN → " –", 否则 " 42.3%"。
func pctSeg(v float64) Seg {
	if nan(v) {
		return Seg{Text: " –"}
	}
	return Seg{Text: " " + fmtPct(v) + "%"}
}

// sepSeg 概览行各域之间的灰色分隔符(与 GPU 行同款)。
func sepSeg() Seg { return Seg{Text: "  |  ", Style: stGray} }

// netRates 汇总所有在线(非 DOWN)网卡的上下行速率; 未就绪或无卡 ok=false。
func (h *Header) netRates() (rx, tx float64, ok bool) {
	for _, n := range h.net.Ifaces {
		if n.Down {
			continue
		}
		rx += n.RBps
		tx += n.TBps
		ok = true
	}
	if !h.net.Ready {
		return 0, 0, false
	}
	return rx, tx, ok
}

// Draw 实现 tview.Widget。
func (h *Header) Draw(screen tcell.Screen) {
	h.Box.Draw(screen)
	x, y, w, innerH := h.GetInnerRect()
	_, scrH := screen.Size()
	// drawGuarded 绘制一行内容并守卫左右边框: 使用反馈 Win11 顶栏右边框「│」消失,
	// 内容若覆盖了边框单元格(终端宽度口径差异)按原样式强制重画。
	drawGuarded := func(row int, fn func()) {
		lc, ls, lok := borderCell(screen, x-1, row)
		rc, rs, rok := borderCell(screen, x+w, row)
		fn()
		restoreBorder(screen, x-1, row, lc, ls, lok)
		restoreBorder(screen, x+w, row, rc, rs, rok)
	}
	row := y
	if h.scopeTitle != "" && row < y+innerH && row < scrH {
		// 作用域系统栏: 居中 decktop 版本 ● 本机/远程地址, 右侧提示(§3.5 v1.2)。
		drawGuarded(row, func() {
			tw := dispWidth(h.scopeTitle)
			tx := x + max((w-tw)/2, 0)
			drawRunes(screen, h.scopeTitle, tx, row, w, stBold)
			if h.scopeHint != "" {
				drawRunes(screen, h.scopeHint, x+max(w-dispWidth(h.scopeHint), 0), row, w, stGray)
			}
		})
		row++
	}
	for _, line := range h.lines {
		if row >= y+innerH || row >= scrH {
			break
		}
		drawGuarded(row, func() { drawSegs(screen, line, x, row, w, true) })
		row++
	}
}

// borderCell 读 (x,y) 既有单元格: 越界 ok=false; 返回边框符与样式供守卫复原。
func borderCell(screen tcell.Screen, x, y int) (rune, tcell.Style, bool) {
	sw, sh := screen.Size()
	if x < 0 || x >= sw || y >= sh {
		return 0, tcell.StyleDefault, false
	}
	r, _, st, _ := screen.GetContent(x, y)
	return r, st, true
}

// restoreBorder 单元格被内容覆盖(符改变)时按原样式重画边框; 原本无符不补。
func restoreBorder(screen tcell.Screen, x, y int, r rune, st tcell.Style, ok bool) {
	if !ok || r == 0 {
		return
	}
	if cur, _, _, _ := screen.GetContent(x, y); cur != r {
		screen.SetContent(x, y, r, nil, st)
	}
}

// dispWidth 文本显示宽度(CJK 按 2); 供作用域栏居中/右对齐计算。
func dispWidth(s string) int {
	n := 0
	for _, r := range s {
		n += max(uniseg.StringWidth(string(r)), 1)
	}
	return n
}

func powerRatio(st gpu.State, lim float64) float64 {
	if lim <= 0 {
		return 0
	}
	return st.Power / lim
}

// ratioSeg 画一个 10 格的方块进度条，按占用率变色。
func ratioSeg(ratio float64) Seg {
	if math.IsNaN(ratio) {
		ratio = 0
	}
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	n := int(math.Round(ratio * 10))
	style := stGreen
	switch {
	case ratio >= 0.9:
		style = stRed
	case ratio >= 0.7:
		style = stYellow
	}
	return Seg{
		Text:  strings.Repeat("█", n) + strings.Repeat("░", 10-n),
		Style: style,
	}
}
