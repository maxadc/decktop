//  v1.2 · remote-web-prd §3.5 全局作用域模型(GWT-R5/R6, 2026-12-24)。
// 约束对照: 主机管理=全屏弹层(不占 Tab 位); 行=本机+各远程(状态/指标, 红线1 离线置灰);
// Enter 选定切作用域(系统栏+全部页取自该机); 离线主机 → 不切换+弹框「主机离线(最后帧 Xs 前)」;
// a/d/r 增删重试(持久化); Esc 取消; 鼠标单击选/双击选定; 无远程主机时 ^B h 直接开添加弹层。
package ui

import (
	"fmt"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"decktop/internal/i18n"
	"decktop/internal/remote"
)

// hostMgmt 主机管理界面(全屏弹层): 行渲染复用 HostsPage。
type hostMgmt struct {
	pg  *HostsPage
	box *tview.Flex
}

// openMgmt 打开主机管理界面(全屏 SetRoot, 同添加弹层机制)。
func (a *App) openMgmt() {
	pg := NewHostsPage()
	pg.RowsFunc = a.hostRows
	if len(pg.rows) == 0 {
		pg.SetLines(a.hostRows(a.paneInnerW()))
	}
	box := tview.NewFlex().SetDirection(tview.FlexRow).AddItem(pg, 0, 1, true)
	box.SetBorder(true).SetTitle(i18n.T("host.mgmt.title")) // 与 notice 弹层同款边框(反馈: 竖线边框缺失)
	a.mgmt = &hostMgmt{pg: pg, box: box}
	a.tv.SetRoot(box, true)
	a.tv.SetFocus(pg)
}

// closeMgmt 关闭管理界面, 还原主 root 与焦点(作用域不变)。
func (a *App) closeMgmt() {
	if a.mgmt == nil {
		return
	}
	a.mgmt = nil
	a.tv.SetRoot(a.root(), true)
	a.tv.SetFocus(a.frame)
}

// mgmtKey 管理界面按键路由(onKey 在 mgmt != nil 时调这里)。
func (a *App) mgmtKey(e *tcell.EventKey) {
	if a.mgmt == nil || e == nil {
		return
	}
	switch e.Key() {
	case tcell.KeyEscape:
		a.closeMgmt()
	case tcell.KeyUp:
		a.mgmt.pg.MoveSel(-1)
	case tcell.KeyDown:
		a.mgmt.pg.MoveSel(1)
	case tcell.KeyEnter:
		a.mgmtEnter(a.mgmt.pg.Selected())
	case tcell.KeyRune:
		switch e.Rune() {
		case 'a':
			a.openAdd() // 成功后 submitAdd 重开 mgmt(见 submitAdd)
		case 'd':
			a.removeHostSel()
		case 'r':
			a.retryHostSel()
		}
	}
}

// mgmtEnter 选定第 row 行: 本机行→切回本机作用域; 远程行→活络则切作用域,
// 离线则不切换+弹框提示(§3.5 v1.2 红线1)。
func (a *App) mgmtEnter(row int) {
	if a.mgmt == nil {
		return
	}
	if row == hostsLocalRow {
		a.closeMgmt()
		a.setScopeLocal()
		return
	}
	idx := row - hostsFirstRemote
	if idx < 0 || idx >= len(a.hosts) {
		return
	}
	c := a.hosts[idx]
	st, offS, _, _ := c.Status()
	if st != remote.StLive { // 离线/不可达/鉴权失败 → 不切换, 弹框提示
		a.closeMgmt()
		a.showNotice(fmt.Sprintf(i18n.T("host.offline.notice"), offS))
		return
	}
	a.closeMgmt()
	a.setScopeRemote(c)
}

// showNotice 全屏提示框(Enter/Esc 关闭); 用于 --connect 回退提示/离线弹框等。
func (a *App) showNotice(msg string) {
	tv := tview.NewTextView().
		SetText(msg).
		SetTextAlign(tview.AlignCenter).
		SetDynamicColors(false)
	tv.SetBorder(true).SetTitle(" decktop ")
	a.notice = tv
	a.tv.SetRoot(tv, true)
	a.tv.SetFocus(tv)
}

// closeNotice 关闭提示框, 还原主 root。
func (a *App) closeNotice() {
	if a.notice == nil {
		return
	}
	a.notice = nil
	a.tv.SetRoot(a.root(), true)
	a.tv.SetFocus(a.frame)
}
