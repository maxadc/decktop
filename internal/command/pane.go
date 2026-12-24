// Package command 在 PTY 中托管外部命令：输出经全屏终端仿真(x/ansi 解析器 +
// 虚拟屏幕网格)还原, 支持 curses 全屏程序的定向覆写与颜色; 按键写回其 stdin。
package command

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"

	"decktop/internal/pty"
)

// Pane 是一条被托管的命令。并发安全：PTY 读协程与 UI 读侧并存。
type Pane struct {
	Name     string
	CmdLine  string
	maxLines int

	ptm   *pty.Pty
	shell *exec.Cmd   // Linux: exec.Cmd 承载子进程
	proc  *os.Process // Windows: ConPTY 子进程(Kill/Wait)

	mu      sync.Mutex
	scr     *Screen      // 全屏仿真状态(网格 + 光标 + 回滚)
	parser  *ansi.Parser // x/ansi 状态机, 驱动 scr
	exited  bool
	started bool // agent 托管时先 Start, TUI 并存不重复拉起(F2 §3.12)
	scroll  int  // 距底部的行数
	w, h    int  // 最近一次的内容区尺寸
	rev     int  // 内容版本号，UI 用它判断要不要刷新
}

// New 创建 Pane。maxLines <= 0 时使用默认 500。
func New(name, cmdLine string, maxLines int) *Pane {
	if maxLines <= 0 {
		maxLines = 500
	}
	p := &Pane{Name: name, CmdLine: cmdLine, maxLines: maxLines}
	p.scr = NewScreen(maxLines)
	p.parser = p.scr.NewParser()
	p.scr.Reply = p.reply // 终端查询(6n/c/DECRQM)直接写回 PTY
	return p
}

// Start 的平台实现在 pane_start_linux.go(/bin/sh -c)与
// pane_start_windows.go(ConPTY + pwsh/powershell), 导出签名一致: Start(w, h int) error。

// StartFailed 把启动错误直接呈现为该页内容。
func (p *Pane) StartFailed(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scr.AppendPlain(fmt.Sprintf("启动失败: %v", err))
	p.scr.AppendPlain("─── 无法启动 ───")
	p.exited = true
	p.rev++
}

// Stop 结束子进程并关闭 PTY。
func (p *Pane) Stop() {
	if p.proc != nil {
		_ = p.proc.Kill() // Windows: ConPTY 子进程
	}
	if p.shell != nil && p.shell.Process != nil {
		_ = p.shell.Process.Kill()
	}
	if p.ptm != nil {
		if p.ptm.Master != nil {
			_ = p.ptm.Master.Close()
		}
		if p.ptm.Slave != nil {
			_ = p.ptm.Slave.Close()
		}
	}
}

// SendInput 把按键原样写入子进程 stdin。
func (p *Pane) SendInput(b []byte) {
	if p.ptm != nil {
		_, _ = p.ptm.WriteInput(b)
	}
}

// Resize 同步窗口尺寸，让子进程按可见区域换行。
func (p *Pane) Resize(w, h int) {
	p.mu.Lock()
	changed := p.w != w || p.h != h
	p.w, p.h = w, h
	if changed {
		p.scr.Resize(w, h)
	}
	p.mu.Unlock()
	if changed && p.ptm != nil {
		p.ptm.SetSize(max(h, 2), max(w, 20))
	}
}

// Cursor 返回光标位置(0 基)与可见性(供 Web 终端帧渲染, F2 §3.12)。
func (p *Pane) Cursor() (x, y int, vis bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.scr.x, p.scr.y, p.scr.CursorVis
}

// Started 报告 PTY 是否已拉起(agent 托管模式防 TUI 重复 Start)。
func (p *Pane) Started() bool { return p.started }

// Revision 是内容版本号，增长说明需要刷新该页。
func (p *Pane) Revision() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rev
}

// Size 返回最近一次同步的内容区尺寸(供 UI 校验 PTY 与可见区一致)。
func (p *Pane) Size() (w, h int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.w, p.h
}

// Mouse 返回子程序请求的鼠标上报级别与编码(xterm ?1000/?1002/?1003 + ?1006)。
// 级别 > 0 时 UI 应把鼠标事件按 xterm 编码透传给子程序, 而不是本地回滚。
func (p *Pane) Mouse() (level int, sgr bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.scr.MouseLevel(), p.scr.MouseSGR()
}

// ScrollBy 负数向上回滚、正数向底部，0 表示回到底部。
// 钳制在 [0, 内容行数-height]：内容不足一屏时滚动无效。
func (p *Pane) ScrollBy(delta, height int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if delta == 0 {
		p.scroll = 0
		p.rev++
		return
	}
	p.scroll -= delta
	all := len(p.scr.ContentRows())
	if p.scroll < 0 {
		p.scroll = 0
	}
	if maxScroll := all - height; p.scroll > maxScroll {
		p.scroll = max(maxScroll, 0)
	}
	p.rev++
}

// Scrolled 报告当前回滚行数。
func (p *Pane) Scrolled() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.scroll
}

// ScreenRows 返回完整可见网格(不裁尾随空行, Web 终端帧渲染用): 恒 height 行,
// 回滚窗+当前网格窗内容不足时顶部补空行(版式/光标行位保持稳定)。
func (p *Pane) ScreenRows(height int) [][]Cell {
	p.mu.Lock()
	defer p.mu.Unlock()
	all := p.scr.ContentRows()
	end := len(all) - p.scroll
	if end < 0 {
		end = 0
	}
	start := max(end-height, 0)
	out := make([][]Cell, 0, height)
	for _, row := range all[start:end] {
		out = append(out, cloneRow(row))
	}
	padW := 80
	if len(out) > 0 && len(out[0]) > 0 {
		padW = len(out[0])
	}
	for len(out) < height {
		out = append(out, blankRow(padW, Cell{}))
	}
	return out
}

// ViewRows 返回应显示的样式行(考虑回滚)。深拷贝格数据, 调用方可在锁外安全渲染。
func (p *Pane) ViewRows(height int) [][]Cell {
	p.mu.Lock()
	defer p.mu.Unlock()
	all := p.scr.ContentRows()
	end := len(all) - p.scroll
	if end < 0 {
		end = 0
	}
	start := max(end-height, 0)
	out := make([][]Cell, 0, end-start)
	for _, row := range all[start:end] {
		out = append(out, cloneRow(row))
	}
	return out
}

// View 是 ViewRows 的纯文本投影(裁剪尾随空格与尾部空行), 供测试与降级展示。
func (p *Pane) View(height int) string {
	rows := p.ViewRows(height)
	for len(rows) > 0 && rowBlank(rows[len(rows)-1]) {
		rows = rows[:len(rows)-1]
	}
	parts := make([]string, len(rows))
	for i, row := range rows {
		parts[i] = strings.TrimRight(cellsString(row), " ")
	}
	return strings.Join(parts, "\n")
}

func cellsString(row []Cell) string {
	var b strings.Builder
	for _, c := range row {
		if c.W == 0 || c.R == 0 {
			continue
		}
		b.WriteRune(c.R)
	}
	return strings.TrimRight(b.String(), " ")
}

// Exited 报告进程是否已结束。
func (p *Pane) Exited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exited
}

func (p *Pane) readLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := p.ptm.Master.Read(buf)
		if n > 0 {
			p.feed(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// feed 把一段原始输出字节喂给解析器: 状态机跨 chunk 续帧, 回调更新网格。
func (p *Pane) feed(b []byte) {
	p.mu.Lock()
	p.parser.Parse(b)
	p.rev++
	p.mu.Unlock()
}

// reply 回应仿真器的终端查询(在 feed 持锁路径上调用, 写 master 不取锁无死锁)。
func (p *Pane) reply(s string) {
	p.SendInput([]byte(s))
}
