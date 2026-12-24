package ui

import (
	"math"
	"strings"

	"github.com/guptarohit/asciigraph"
	"github.com/rivo/uniseg"
)

// RenderPlot 绘制一个带 Y 轴刻度的纯文本图（areaW 总宽、areaH 行）, 返回恰好 areaH 行。
//
// line 模式与原版一致, 直接用原版同款库 asciigraph v0.9.0:
// 每个采样点一列(Width=图区列数, 内部做线性插值), 相邻点水平段用 ─,
// 台阶处用圆角 ╰╮╭╯ 连接, 跨行落差用 │, 刻度列自带 ┤ 轴(精度按数量级
// 自动选择, 顶刻度=序列最大值)。因此 vmax/ticks/fmtFn 在 line 模式不生效。
//
// bar 模式为移植版扩展(原版没有), 沿用 ▓ 柱 + 自绘刻度。
//
// 纯函数、无颜色, 方便单测。
func RenderPlot(vals []float64, vmax float64, ticks int, fmtFn func(float64) string, mode string, areaW, areaH int) []string {
	if mode == "bar" {
		return renderBars(vals, vmax, ticks, fmtFn, areaW, areaH)
	}
	return renderSmooth(vals, areaW, areaH)
}

// renderSmooth 调 asciigraph 画原版同款丝滑折线。
func renderSmooth(vals []float64, areaW, areaH int) []string {
	return smoothLines(vals, areaW, areaH, asciigraph.LowerBound(0))
}

// RenderBusyChart 画 0–100 固定刻度的使用率曲线(io 页活动时间):
// 与 Chart 页同款丝滑折线, 但顶刻度恒为 100, 便于横向比较各盘。
func RenderBusyChart(vals []float64, areaW, areaH int) []string {
	return smoothLines(vals, areaW, areaH,
		asciigraph.LowerBound(0), asciigraph.UpperBound(100), asciigraph.Precision(0))
}

// RenderRateChart 画粘滞峰值刻度的速率曲线(io 页读/写模式, PRD io-curve-mode §3.3):
// 下界恒 0, 上界 top = 页面层粘滞后的轴顶(已换算到轴单位, 只增不减)——刻度只随
// 真实新高爬坡一次后焊死, 消灭逐秒自适应锯齿。top<=0(窗口从未有吞吐)走自适应,
// asciigraph 对全 0 序列自绘单行 0.0 轴(实测不崩、无乱值)。
func RenderRateChart(vals []float64, top float64, areaW, areaH int) []string {
	if top <= 0 {
		return smoothLines(vals, areaW, areaH, asciigraph.LowerBound(0))
	}
	return smoothLines(vals, areaW, areaH,
		asciigraph.LowerBound(0), asciigraph.UpperBound(top))
}

// smoothLines 是 line 模式的共用管线: Height=areaH-1 恰好产出 areaH 行;
// 刻度列宽随数值位数自动变化, 先探针渲染一次找到轴列(┤/┼), 其右侧第一列
// 才是绘图区, 据此设定真正的图区宽度, 保证整体不超 areaW。
func smoothLines(vals []float64, areaW, areaH int, opts ...asciigraph.Option) []string {
	if areaH < 2 {
		areaH = 2
	}
	out := make([]string, areaH)
	blank := strings.Repeat(" ", areaW)
	for i := range out {
		out[i] = blank
	}
	if len(vals) == 0 {
		return out
	}
	plot := func(w int) []string {
		o := append([]asciigraph.Option{
			asciigraph.Height(areaH - 1),
			asciigraph.Width(max(w, 1)),
		}, opts...)
		return strings.Split(asciigraph.Plot(vals, o...), "\n")
	}
	probe := plot(1)[0]
	axisCol := -1
	for i, r := range probe {
		if r == '┤' || r == '┼' {
			axisCol = i
			break
		}
	}
	if axisCol < 0 {
		axisCol = min(3, areaW-1)
	}
	lines := plot(areaW - axisCol - 1)
	for i := 0; i < areaH && i < len(lines); i++ {
		out[i] = padRight(lines[i], areaW)
	}
	return out
}

// renderBars bar 模式: 数据靠右、每点一柱, 刻度逐行排列(vmax 线性递减到 0)。
func renderBars(vals []float64, vmax float64, ticks int, fmtFn func(float64) string, areaW, areaH int) []string {
	if vmax <= 0 {
		vmax = 1
	}
	if areaH < 2 {
		areaH = 2
	}
	t := min(ticks, areaH)
	if t < 2 {
		t = 2
	}
	labels := make([]string, t)
	labelW := 0
	for i := 0; i < t; i++ {
		labels[i] = fmtFn(vmax * float64(t-1-i) / float64(t-1))
		if n := uniseg.StringWidth(labels[i]); n > labelW {
			labelW = n
		}
	}
	plotW := max(areaW-labelW-1, 1)
	rows := make([][]rune, areaH)
	for r := range rows {
		rows[r] = []rune(strings.Repeat(" ", plotW))
	}
	yOf := func(v float64) int {
		r := areaH - 1 - int(math.Round(v/vmax*float64(areaH-1)))
		return max(0, min(areaH-1, r))
	}
	n := len(vals)
	if n > plotW {
		vals = vals[n-plotW:]
		n = plotW
	}
	// 数据靠右; 空历史不画柱。
	for i, v := range vals {
		if v <= 0 {
			continue
		}
		x := plotW - n + i
		for rr := yOf(v); rr < areaH; rr++ {
			rows[rr][x] = '▓'
		}
	}

	out := make([]string, 0, areaH)
	for r := 0; r < areaH; r++ {
		lab := ""
		if r < t {
			lab = labels[r] // 刻度逐行: 第 r 行就是 labels[r]
		}
		out = append(out, padRight(
			strings.Repeat(" ", labelW-uniseg.StringWidth(lab))+lab+" "+string(rows[r]),
			areaW))
	}
	return out
}

// padRight 按显示宽度补空格到 width。
func padRight(s string, width int) string {
	n := uniseg.StringWidth(s)
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}

// bandLeftCol 从渲染好的图行里探测曲线绘图区起点列(横轴 ┼, 缺则退 ┤, 再缺退 0
// 顶格): 刻度列宽随数值位数自动变化(雷区备忘: 须先探针再定宽), 所以只能从
// 实际渲染行现探。信息带/说明行挂曲线左端下方(┼ 后第一列), 不与左刻度列打架。
// 图行只含单宽字符(数字/箱线), rune 下标即显示列。
func bandLeftCol(lines []string) int {
	for _, mark := range []rune{'┼', '┤'} {
		for _, ln := range lines {
			for i, r := range ln {
				if r == mark {
					return i + 1
				}
			}
		}
	}
	return 0
}
