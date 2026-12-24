//go:build windows

// Windows 非 NVIDIA 后端: PDH 性能计数器(pdh.dll), 纯 syscall 无 cgo。
// 覆盖 AMD/Intel(以及无 nvidia-smi 时的 NVIDIA)WDDM 显卡:
//   - GPU Engine(*)\Utilization Percentage   → 各引擎利用率, 按适配器取最大
//   - GPU Adapter Memory(*)\Dedicated Usage  → 专用显存占用(bytes)
//   - GPU Process Memory(*)\Dedicated Usage  → 进程显存占用
// PDH 无功率/温度/显存总量接口 → Power=0, Temp=NaN(UI 显 –), MemTotal=0。
// 参考实现: prometheus-community/windows_exporter internal/pdh(Apache-2.0)。
package gpu

import (
	"fmt"
	"math"
	"sort"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modPDH                   = syscall.NewLazyDLL("pdh.dll")
	procPdhOpenQuery         = modPDH.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounter = modPDH.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData  = modPDH.NewProc("PdhCollectQueryData")
	procPdhGetFormattedArr   = modPDH.NewProc("PdhGetFormattedCounterArrayW")
	procPdhCloseQuery        = modPDH.NewProc("PdhCloseQuery")
)

const (
	pdhSuccess  = 0
	pdhMoreData = 0x800007D2
	pdhNoCnt    = 0xC0000BB9 // PDH_CSTATUS_NO_COUNTER
	pdhValid    = 0
	pdhNew      = 1
)

// pdhFmtValue 对应 C 的 PDH_FMT_COUNTERVALUE 联合(double 特化)。
type pdhFmtValue struct {
	CStatus     uint32
	DoubleValue float64 // Go 自动补齐到偏移 8, 与 C 布局一致
}

// pdhFmtItem 对应 PDH_FMT_COUNTERVALUE_ITEM_W。
type pdhFmtItem struct {
	SzName   *uint16
	FmtValue pdhFmtValue
}

// pdhSource 持有常驻 query 与三个通配计数器句柄。
type pdhSource struct {
	query                 uintptr
	hEng, hMem, hProc     uintptr
	init                  bool
	dead                  bool // 计数器不存在(老系统/无 WDDM) → 永久静默降级
}

func newAltSource() altSource { return &pdhSource{} }

// altAvailable 探测 PDH GPU 计数器是否存在(开 query + 加一个计数器)。
func altAvailable() bool {
	var q uintptr
	if ret, _, _ := procPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&q))); ret != pdhSuccess {
		return false
	}
	defer procPdhCloseQuery.Call(q)
	var h uintptr
	return pdhAdd(q, `\GPU Adapter Memory(*)\Dedicated Usage`, &h) == pdhSuccess
}

func pdhAdd(q uintptr, path string, h *uintptr) uintptr {
	pt, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0xFFFFFFFF
	}
	ret, _, _ := procPdhAddEnglishCounter.Call(q, uintptr(unsafe.Pointer(pt)), 0, uintptr(unsafe.Pointer(h)))
	return ret
}

func (p *pdhSource) ensure() error {
	if p.init {
		return nil
	}
	if ret, _, _ := procPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&p.query))); ret != pdhSuccess {
		return fmt.Errorf("PdhOpenQueryW: 0x%X", ret)
	}
	counters := []struct {
		path string
		h    *uintptr
	}{
		{`\GPU Engine(*)\Utilization Percentage`, &p.hEng},
		{`\GPU Adapter Memory(*)\Dedicated Usage`, &p.hMem},
		{`\GPU Process Memory(*)\Dedicated Usage`, &p.hProc},
	}
	for _, c := range counters {
		if ret := pdhAdd(p.query, c.path, c.h); ret != pdhSuccess {
			procPdhCloseQuery.Call(p.query)
			p.query = 0
			if ret == pdhNoCnt {
				p.dead = true // 无 GPU 计数器, 静默降级(与无 nvidia-smi 同行为)
				return nil
			}
			return fmt.Errorf("pdh add %s: 0x%X", c.path, ret)
		}
	}
	p.init = true
	return nil
}

func (p *pdhSource) sampleAlt() ([]State, map[int][]Proc, error) {
	if p.dead {
		return nil, nil, nil
	}
	if err := p.ensure(); err != nil {
		return nil, nil, err
	}
	if ret, _, _ := procPdhCollectQueryData.Call(p.query); ret != pdhSuccess {
		return nil, nil, fmt.Errorf("PdhCollectQueryData: 0x%X", ret)
	}
	engItems, err := pdhReadArr(p.hEng)
	if err != nil {
		return nil, nil, err
	}
	memItems, err := pdhReadArr(p.hMem)
	if err != nil {
		return nil, nil, err
	}
	procItems, err := pdhReadArr(p.hProc)
	if err != nil {
		return nil, nil, err
	}

	util := map[string]float64{} // adapter → 各引擎利用率取最大
	mem := map[string]float64{}  // adapter → 专用显存占用 bytes
	type praw struct {
		pid int
		ad  string
		mem float64
	}
	var procs []praw
	for _, it := range engItems {
		if !pdhItemOK(it) {
			continue
		}
		_, ad := parsePDHInstance(windows.UTF16PtrToString(it.SzName))
		if ad == "" {
			continue
		}
		if v, ok := util[ad]; !ok || it.FmtValue.DoubleValue > v {
			util[ad] = it.FmtValue.DoubleValue
		}
	}
	for _, it := range memItems {
		if !pdhItemOK(it) {
			continue
		}
		_, ad := parsePDHInstance(windows.UTF16PtrToString(it.SzName))
		if ad == "" {
			continue
		}
		mem[ad] = it.FmtValue.DoubleValue
	}
	for _, it := range procItems {
		if !pdhItemOK(it) {
			continue
		}
		pid, ad := parsePDHInstance(windows.UTF16PtrToString(it.SzName))
		if pid <= 0 || ad == "" {
			continue
		}
		procs = append(procs, praw{pid: pid, ad: ad, mem: it.FmtValue.DoubleValue})
	}
	if len(mem) == 0 && len(util) == 0 {
		return nil, nil, nil // 无适配器项, 不是错误
	}
	// 适配器列表以显存计数器为准(引擎项可能含瞬时项); 排序键 phys_N。
	adapters := make([]string, 0, len(mem))
	for ad := range mem {
		adapters = append(adapters, ad)
	}
	if len(adapters) == 0 {
		for ad := range util {
			adapters = append(adapters, ad)
		}
	}
	sort.Slice(adapters, func(i, j int) bool {
		pi, _ := pdhPhysOf(adapters[i])
		pj, _ := pdhPhysOf(adapters[j])
		return pi < pj
	})
	const physBad = 1 << 30
	states := make([]State, 0, len(adapters))
	outProcs := map[int][]Proc{}
	for i, ad := range adapters {
		phys, ok := pdhPhysOf(ad)
		if !ok {
			phys = physBad + i // 解析不出 phys 编号时保证 Index 唯一
		}
		states = append(states, State{
			Index:    phys,
			Name:     fmt.Sprintf("GPU%d", phys), // PDH 实例名无商品名
			Util:     clampPct(util[ad]),
			MemUsed:  mem[ad] / (1024 * 1024),
			MemTotal: 0, // PDH 无显存总量接口
			Temp:     math.NaN(),
		})
		for _, pr := range procs {
			if pr.ad == ad {
				outProcs[phys] = append(outProcs[phys], Proc{PID: pr.pid, MemMiB: pr.mem / (1024 * 1024)})
			}
		}
	}
	return states, outProcs, nil
}

func pdhItemOK(it pdhFmtItem) bool {
	return it.SzName != nil && (it.FmtValue.CStatus == pdhValid || it.FmtValue.CStatus == pdhNew)
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// pdhReadArr 复刻 windows_exporter 的缓冲循环: 1 字节探路 → MoreData
// 则按报告尺寸扩缓冲重试, 成功时 itemCount 为实际项数。
func pdhReadArr(h uintptr) ([]pdhFmtItem, error) {
	buf := make([]byte, 1)
	itemCount := uint32(0)
	for i := 0; i < 8; i++ {
		bytesNeeded := uint32(len(buf))
		ret, _, _ := procPdhGetFormattedArr.Call(h,
			uintptr(unsafe.Pointer(&bytesNeeded)),
			uintptr(unsafe.Pointer(&itemCount)),
			uintptr(unsafe.Pointer(&buf[0])))
		if ret == pdhSuccess {
			break
		}
		if ret != pdhMoreData {
			return nil, fmt.Errorf("PdhGetFormattedCounterArrayW: 0x%X", ret)
		}
		if bytesNeeded <= uint32(len(buf)) {
			return nil, fmt.Errorf("pdh: buffer size loop 0x%X", ret)
		}
		buf = make([]byte, bytesNeeded)
	}
	if itemCount == 0 {
		return nil, nil
	}
	if uint64(itemCount)*uint64(unsafe.Sizeof(pdhFmtItem{})) > uint64(len(buf)) {
		return nil, fmt.Errorf("pdh: itemCount %d 超出缓冲 %d", itemCount, len(buf))
	}
	return unsafe.Slice((*pdhFmtItem)(unsafe.Pointer(&buf[0])), itemCount), nil
}