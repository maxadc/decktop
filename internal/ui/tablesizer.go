package ui

import "strings"

// tablesizer.go — 表格粘滞列宽(已批 A 策略)统一实现。
//
// 症状: tableJoin 每次按"本秒内容"的最长单元格定宽, 而监视表格每秒换血
// (PID 位数、速率档位、进程/设备集合变化), 列边界随之横移 → 视觉跳动。
// 对策: 每列宽度 = 开机以来历史最长, 只增不减; 列边界与内容脱钩。
// 只在 UI 线程使用, 无需加锁。

// tableSizer 粘滞列宽状态。stick 每帧对全新构建的 rows 调用一次(补空格不叠加)。
type tableSizer struct {
	widths []int
	skip   []int // 不参与锁定的列(如进程表末列名字: 要按剩余宽度截断, 不能预撑)
	left   []int // 左对齐列(补尾部空格); 其余列右对齐(补头部空格)
}

// stick 抬升各列历史最宽, 并把单元格预补齐到粘滞宽。
func (s *tableSizer) stick(head []string, rows [][]string) {
	if n := len(head); len(s.widths) < n {
		s.widths = append(s.widths, make([]int, n-len(s.widths))...)
	}
	in := func(list []int, i int) bool {
		for _, v := range list {
			if v == i {
				return true
			}
		}
		return false
	}
	for i, h := range head {
		if !in(s.skip, i) {
			s.widths[i] = max(s.widths[i], strW(h))
		}
	}
	for _, r := range rows {
		for i := range r {
			if i < len(s.widths) && !in(s.skip, i) {
				s.widths[i] = max(s.widths[i], strW(r[i]))
			}
		}
	}
	for _, r := range rows {
		for i, cell := range r {
			if i >= len(s.widths) || in(s.skip, i) {
				continue
			}
			gap := strings.Repeat(" ", max(s.widths[i]-strW(cell), 0))
			if in(s.left, i) {
				r[i] = cell + gap
			} else {
				r[i] = gap + cell
			}
		}
	}
}
