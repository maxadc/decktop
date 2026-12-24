package ui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/rivo/uniseg"
)

// line 模式 = 原版 asciigraph 行为: 顶刻度 = 序列最大值, 自带 ┤ 轴,
// 台阶处出现圆角/竖线连接, 恰好返回 areaH 行且不超宽。
func TestRenderPlotSmoothLine(t *testing.T) {
	fmtFn := func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }
	vals := []float64{320, 320, 320, 240, 240, 60, 60, 280, 280}
	rows := RenderPlot(vals, 320, 10, fmtFn, "line", 40, 10)
	if len(rows) != 10 {
		t.Fatalf("应有 10 行, got %d", len(rows))
	}
	joined := strings.Join(rows, "\n")
	if !strings.Contains(joined, "┤") {
		t.Fatalf("应自带 ┤ 轴列: %s", joined)
	}
	if !strings.HasPrefix(strings.TrimSpace(rows[0]), "320") {
		t.Fatalf("顶刻度应为序列最大值 320: %q", rows[0])
	}
	if !strings.Contains(joined, "╮") && !strings.Contains(joined, "╯") {
		t.Fatalf("值变化处应有圆角连接 ╮/╯: %s", joined)
	}
	if !strings.Contains(joined, "│") {
		t.Fatalf("跨行落差应有 │: %s", joined)
	}
	for i, r := range rows {
		if n := uniseg.StringWidth(r); n > 40 {
			t.Fatalf("第 %d 行超宽 %d: %q", i, n, r)
		}
	}
}

// 空历史时不应崩溃, 且保持行数。
func TestRenderPlotSmoothEmpty(t *testing.T) {
	fmtFn := func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }
	rows := RenderPlot(nil, 320, 10, fmtFn, "line", 40, 10)
	if len(rows) != 10 {
		t.Fatalf("应有 10 行, got %d", len(rows))
	}
	for _, r := range rows {
		if strings.TrimSpace(r) != "" {
			t.Fatalf("空历史应为空白行: %q", r)
		}
	}
}

func TestRenderPlotBarMode(t *testing.T) {
	fmtFn := func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }
	rows := RenderPlot([]float64{300}, 320, 6, fmtFn, "bar", 20, 6)
	if !strings.Contains(rows[1], "▓") {
		t.Fatalf("bar 模式应从高处填充: %q", rows[1])
	}
	if !strings.HasPrefix(strings.TrimSpace(rows[0]), "320") {
		t.Fatalf("bar 模式顶刻度应为 vmax 320: %q", rows[0])
	}
}

// 0–100 固定刻度: 无论数据多小, 顶刻度恒为 100、底为 0, 行数恰好。
func TestRenderBusyChart(t *testing.T) {
	rows := RenderBusyChart([]float64{3, 5, 4}, 40, 8)
	if len(rows) != 8 {
		t.Fatalf("应恰好 8 行, got %d", len(rows))
	}
	if !strings.HasPrefix(strings.TrimSpace(rows[0]), "100") {
		t.Fatalf("顶刻度应恒为 100: %q", rows[0])
	}
	if !strings.HasPrefix(strings.TrimSpace(rows[7]), "0") {
		t.Fatalf("底刻度应为 0: %q", rows[7])
	}
	if !strings.Contains(strings.Join(rows, "\n"), "┤") {
		t.Fatalf("应自带 ┤ 轴: %q", rows)
	}
	for i, r := range rows {
		if n := uniseg.StringWidth(r); n > 40 {
			t.Fatalf("第 %d 行超宽 %d: %q", i, n, r)
		}
	}
}

func TestRenderPlotTooFewRows(t *testing.T) {
	fmtFn := func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }
	rows := RenderPlot([]float64{1}, 320, 10, fmtFn, "line", 20, 3)
	if len(rows) != 3 {
		t.Fatalf("应恰好 3 行: %v", rows)
	}
}
