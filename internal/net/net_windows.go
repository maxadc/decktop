//go:build windows

// P1 windows-platform-prd(GWT-W1/W4): GetIfTable2(64 位计数)差分速率;
// 名称 FriendlyName(Alias); DOWN=OperStatus!=Up; 过滤 loopback/vEthernet(WSL/
// Hyper-V)/Teredo/ISATAP/PPP; IP 用 std net.Interfaces()(realAddrs 共享);
// 连接数 GetTcpTable2+GetExtendedUdpTable 行数。纯 syscall 无 cgo。
package net

import (
	"context"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ifOperStatusUp = 1
	// IfType 排除名单: 24=软件回环(Teredo 也在此), 131=IP 隧道(ISATAP/6to4)。
	ifTypeSoftwareLoopback = 24
	ifTypeIPTunnel         = 131
	// 连接表 tableClass: 5 = OWNER_PID_ALL(v4+v6 全行)。
	tcpTableOwnerPidAll = 5
	udpTableOwnerPidAll = 5
)

var iphlpapi = windows.NewLazySystemDLL("iphlpapi.dll")

// Monitor 与 disk.Monitor 同构: 周期差分, 读失败沿用上帧。
type Monitor struct {
	historySize int

	prev       map[string]counters
	prevTime   time.Time
	lastIfaces []Iface
	tcp, udp   int
	histRX     map[string][]RatePoint
	histTX     map[string][]RatePoint
	ready      bool
	lastErr    string
}

func NewMonitor(historySize int) *Monitor {
	return &Monitor{
		historySize: historySize,
		prev:        map[string]counters{},
		histRX:      map[string][]RatePoint{},
		histTX:      map[string][]RatePoint{},
	}
}

// Run 阻塞循环采样, ctx 取消时退出。
func (m *Monitor) Run(ctx context.Context, interval time.Duration, out chan<- Snapshot) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		m.sample()
		out <- m.snapshot()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type winIface struct {
	name     string
	ifType   uint32
	operUp   bool
	counters counters
}

func (m *Monitor) sample() {
	wifs, err := ifTable()
	if err != nil {
		m.lastErr = "读取网卡表失败: " + err.Error()
		return
	}
	addrs := map[string]AddrInfo{}
	for _, a := range realAddrs() {
		addrs[a.Name] = a
	}
	cur := map[string]counters{}
	for _, w := range wifs {
		cur[w.name] = w.counters
	}

	now := time.Now()
	dt := now.Sub(m.prevTime).Seconds()

	var ifaces []Iface
	for _, w := range wifs {
		if !winVisible(w) {
			continue
		}
		d := Iface{Name: w.name, IP: pickIP(addrs[w.name])}
		if p, ok := m.prev[w.name]; ok && dt > 0 {
			d.RBps, d.TBps = rate(p, w.counters, dt)
			// 速率点带采样时刻, 供"5s均"按墙上时间窗过滤(同 disk 侧)
			m.histRX[w.name] = trimOldest(append(m.histRX[w.name], RatePoint{At: now, Bps: d.RBps}), m.historySize)
			m.histTX[w.name] = trimOldest(append(m.histTX[w.name], RatePoint{At: now, Bps: d.TBps}), m.historySize)
			m.ready = true
		}
		d.Down = !w.operUp
		ifaces = append(ifaces, d)
	}
	if len(ifaces) == 0 {
		m.prev, m.prevTime, m.lastErr = cur, now, ""
		return
	}
	sort.SliceStable(ifaces, func(i, j int) bool { return ifaces[i].Name < ifaces[j].Name })
	m.tcp = countTable("GetExtendedTcpTable", syscall.AF_INET, tcpTableOwnerPidAll) +
		countTable("GetExtendedTcpTable", syscall.AF_INET6, tcpTableOwnerPidAll)
	m.udp = countTable("GetExtendedUdpTable", syscall.AF_INET, udpTableOwnerPidAll) +
		countTable("GetExtendedUdpTable", syscall.AF_INET6, udpTableOwnerPidAll)
	m.lastIfaces, m.prev, m.prevTime, m.lastErr = ifaces, cur, now, ""
}

// ifTable 取全部网卡(名称/IfType/OperStatus/收发字节)。
func ifTable() ([]winIface, error) {
	var tbl *windows.MibIfTable2
	if err := windows.GetIfTable2Ex(windows.MibIfTableNormal, &tbl); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(tbl))))
	if tbl == nil {
		return nil, nil
	}
	rows := unsafe.Slice(&tbl.Table[0], tbl.NumEntries)
	out := make([]winIface, 0, len(rows))
	for _, r := range rows {
		name := utf16Trim(r.Alias[:])
		if name == "" {
			name = utf16Trim(r.Description[:])
		}
		out = append(out, winIface{
			name:     name,
			ifType:   r.Type,
			operUp:   r.OperStatus == ifOperStatusUp,
			counters: counters{rxBytes: r.InOctets, txBytes: r.OutOctets},
		})
	}
	return out, nil
}

// winVisible: 物理/虚拟网卡显示, 过滤回环/vEthernet(WSL/Hyper-V)/Teredo/
// ISATAP/PPP; tun/tap/wg(IfType 53 propVirtual)保留(VPN 要显示)。
func winVisible(w winIface) bool {
	if w.ifType == ifTypeSoftwareLoopback || w.ifType == ifTypeIPTunnel {
		return false
	}
	n := strings.ToLower(w.name)
	for _, p := range []string{"vethernet", "loopback", "teredo", "isatap", "ppp", "hyper-v"} {
		if strings.Contains(n, p) {
			return false
		}
	}
	return w.name != ""
}

// countTable 调 iphlpapi 连接表 API 取行数(两次调用: 先取大小再填表)。
// af: AF_INET/AF_INET6, v4+v6 分别计数(同 Linux /proc/net/{tcp,tcp6} 口径)。
func countTable(procName string, af, class int) int {
	p := iphlpapi.NewProc(procName)
	var size uint32
	// 第一次: 空缓冲拿所需大小
	r1, _, _ := p.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(af), uintptr(class), 0)
	if r1 != 0 && syscall.Errno(r1) != errInsufficientBuffer {
		return 0
	}
	if size == 0 {
		return 0
	}
	buf := make([]byte, size)
	r1, _, _ = p.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(af), uintptr(class), 0)
	if r1 != 0 {
		return 0
	}
	// NumEntries 在表头(偏移 0, 4 字节)
	return int(readU32(buf))
}

const errInsufficientBuffer = syscall.Errno(122)

func readU32(b []byte) uint32 {
	if len(b) < 4 {
		return 0
	}
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func utf16Trim(a []uint16) string {
	n := 0
	for n < len(a) && a[n] != 0 {
		n++
	}
	return strings.TrimSpace(syscall.UTF16ToString(a[:n]))
}
