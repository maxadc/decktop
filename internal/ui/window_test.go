package ui

import (
	"testing"
	"time"
)

// 窗口角标与峰标签必须同源换算(PRD §3.2 "标签不许撒谎"): 同一个函数喂两者。
func TestChartWindowLabels(t *testing.T) {
	cases := []struct {
		dur   time.Duration // = history_size × interval
		human string        // 角标 "窗口: 最近<human>"
		tag   string        // 峰标签 "<tag>峰"
	}{
		{120 * time.Second, "最近2分钟", "2min"},    // 默认 120×1s
		{240 * time.Second, "最近4分钟", "4min"},    // -i 2s(历史仍 120 点)
		{600 * time.Second, "最近10分钟", "10min"},  // -i 5s
		{300 * time.Second, "最近5分钟", "5min"},    // 60×5s
		{2 * time.Hour, "最近2小时", "2h"},          // 120×60s
		{45 * time.Second, "最近45秒", "45s"},      // 45×1s
		{100 * time.Second, "最近1分钟40秒", "100s"}, // 100×1s 非整分, 保留精确值
	}
	for _, c := range cases {
		human, tag := chartWindow(c.dur)
		if human != c.human || tag != c.tag {
			t.Errorf("chartWindow(%v) = (%q,%q), want (%q,%q)", c.dur, human, tag, c.human, c.tag)
		}
	}
}
