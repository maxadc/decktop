package ui

import (
	"decktop/internal/i18n"
	"fmt"
	"time"
)

// chartWindow 把曲线显示窗口时长(= history_size × interval, 随 -i 动态换算)
// 折算成两个**同源**标签文本(PRD io-net-readout §3.2 "标签不许撒谎"):
// 曲线区右上角角标的人话形态i18n.T("win.last.2m"), 与峰标签宽度 tag(页面拼上"峰"成"2min峰")。
// 默认 120×1s → 2 分钟; -i 2s → 4 分钟; -i 5s → 10 分钟。
// 非整分钟/整小时的自定义组合保留精确值(如 100s → "最近1分钟40秒"/"100s"), 不四舍五入。
func chartWindow(dur time.Duration) (human, tag string) {
	s := int64(dur.Round(time.Second) / time.Second)
	switch {
	case s >= 3600 && s%3600 == 0:
		return fmt.Sprintf(i18n.T("win.last.hours"), s/3600), fmt.Sprintf(i18n.T("win.tag.hours"), s/3600)
	case s >= 60 && s%60 == 0:
		return fmt.Sprintf(i18n.T("win.last.minutes"), s/60), fmt.Sprintf(i18n.T("win.tag.minutes"), s/60)
	case s >= 60:
		return fmt.Sprintf(i18n.T("win.last.minsec"), s/60, s%60), fmt.Sprintf("%ds", s)
	default:
		return fmt.Sprintf(i18n.T("win.last.secs"), s), fmt.Sprintf("%ds", s)
	}
}
