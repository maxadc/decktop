//go:build windows

// P1 windows-platform-prd(GWT-W1/W3): \\.\PhysicalDriveN + IOCTL_DISK_PERFORMANCE
// (0x70020 = CTL_CODE(IOCTL_DISK_BASE, 0x0008, BUFFERED, ANY); 0x70048 是
// GET_PARTITION_INFO_EX, 用错会报 ERROR_INSUFFICIENT_BUFFER → 全部盘被跳过)。
// 差分: 读/写 Bps、活动% = 100-(ΔIdleTime/ΔQueryTime*100) 钳 0..100(并集口径,
// 不用 ReadTime+WriteTime 相加); IdleTime/QueryTime 均为 64 位 100ns 计数(无需回绕补偿);
// 响应 ms 无源→NaN(–); 型号 IOCTL_STORAGE_QUERY_PROPERTY(ProductIdOffset 在描述符
// 偏移 20, 属性字符串 ASCII/UTF16 双解码, ProductId 空回落 VendorId);
// 盘符枚举 QueryDosDevice + IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS 映射物理盘号,
// 多卷逗号并列如 "C: D:", 无则空。纯 syscall 无 cgo。
package disk

import (
	"context"
	"encoding/binary"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ioctlDiskPerformance      = 0x00070020 // CTL_CODE(IOCTL_DISK_BASE, 0x0008, BUFFERED, ANY)
	ioctlStorageQueryProperty = 0x002D1400
	ioctlVolumeGetDiskExtents = 0x00560000 // CTL_CODE(IOCTL_VOLUME_BASE, 0, BUFFERED, ANY)
	fileShareRW               = 0x1 | 0x2
	openExisting              = 0x3
	maxPhysDrives             = 32
)

// winCounters 是 Windows 磁盘性能计数(差分用); IdleTime/QueryTime 为 64 位
// 100ns 计数(与 Linux counters 字段不同源)。
type winCounters struct {
	readBytes uint64
	written   uint64
	idleTime  uint64 // 累计空闲 100ns
	queryTime uint64 // 累计查询时间 100ns(驱动时钟, 作活动%分母)
}

// diskPerformance 镜像 ntdddisk.h 的 DISK_PERFORMANCE(字段序/宽度必须一致,
// 否则驱动按缓冲区大小判定报 ERROR_INSUFFICIENT_BUFFER)。
type diskPerformance struct {
	BytesRead, BytesWritten int64
	ReadTime, WriteTime     int64
	IdleTime                int64 // LARGE_INTEGER, 100ns
	ReadCount               uint32
	WriteCount              uint32
	QueueDepth              uint32
	SplitCount              uint32
	QueryTime               int64 // LARGE_INTEGER, 100ns
	StorageDeviceNumber     uint32
	StorageManagerName      [8]uint16
}

// Monitor 周期性做差分采样, 同 gpu.Monitor 的模式。
type Monitor struct {
	historySize int

	models    map[string]string
	prev      map[string]winCounters
	prevTime  time.Time
	lastDisks []Disk
	hist      map[string][]float64
	rates     map[string][]RatePoint
	lastErr   string
}

// NewMonitor 创建采集器, historySize 为每盘曲线保留点数。
func NewMonitor(historySize int) *Monitor {
	return &Monitor{
		historySize: historySize,
		models:      map[string]string{},
		prev:        map[string]winCounters{},
		hist:        map[string][]float64{},
		rates:       map[string][]RatePoint{},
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

func (m *Monitor) sample() {
	volumes := driveLettersByPhys() // 物理盘名 → "C: D:"
	var disks []Disk
	cur := map[string]winCounters{}
	now := time.Now()
	dt := now.Sub(m.prevTime).Seconds()

	for n := 0; n < maxPhysDrives; n++ {
		name := "PhysicalDrive" + itoa(n)
		path := `\\.\` + name
		pp, perr := syscall.UTF16PtrFromString(path)
		if perr != nil {
			continue
		}
		h, err := windows.CreateFile(pp, 0, fileShareRW, nil, openExisting, 0, 0)
		if err != nil {
			continue // 不存在/无权限: 跳过
		}
		var dp diskPerformance
		outLen := uint32(unsafe.Sizeof(dp))
		err = windows.DeviceIoControl(h, ioctlDiskPerformance, nil, 0,
			(*byte)(unsafe.Pointer(&dp)), outLen, &outLen, nil)
		if err != nil {
			windows.CloseHandle(h)
			continue // 非磁盘设备(如 CD-ROM)或占用: 跳过
		}
		windows.CloseHandle(h)

		c := winCounters{
			readBytes: uint64(dp.BytesRead),
			written:   uint64(dp.BytesWritten),
			idleTime:  uint64(dp.IdleTime),
			queryTime: uint64(dp.QueryTime),
		}
		cur[name] = c

		d := Disk{Name: name, Model: m.model(path), Mount: volumes[name], RespMs: nan, Temp: nan}
		if p, ok := m.prev[name]; ok && dt > 0 {
			d.RBps = float64(sub(p.readBytes, c.readBytes)) / dt
			d.WBps = float64(sub(p.written, c.written)) / dt
			// 活动% = 100 − 空闲占比(并集口径, 钳 0..100); 分母 = ΔQueryTime(驱动时钟),
			// 驱动未推进时回落墙钟 dt(100ns 单位), 避免除零。
			dq := sub(p.queryTime, c.queryTime)
			if dq == 0 {
				dq = uint64(dt * 1e7)
			}
			idlePct := float64(sub(p.idleTime, c.idleTime)) / float64(dq) * 100
			d.BusyPct = 100 - idlePct
			if d.BusyPct < 0 {
				d.BusyPct = 0
			}
			if d.BusyPct > 100 {
				d.BusyPct = 100
			}
			m.hist[name] = trimOldest(append(m.hist[name], d.BusyPct), m.historySize)
			m.rates[name] = trimOldest(append(m.rates[name],
				RatePoint{At: now, RBps: d.RBps, WBps: d.WBps}), m.historySize)
		}
		disks = append(disks, d)
	}
	if len(disks) == 0 {
		m.lastErr = ""
		m.prev, m.prevTime = cur, now
		return
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].Name < disks[j].Name })
	m.lastDisks, m.prev, m.prevTime, m.lastErr = disks, cur, now, ""
}

func (m *Monitor) snapshot() Snapshot {
	s := Snapshot{
		At:    time.Now(),
		Disks: m.lastDisks,
		Hist:  map[string][]float64{},
		Rates: map[string][]RatePoint{},
		Err:   m.lastErr,
	}
	for k, v := range m.hist {
		s.Hist[k] = append([]float64(nil), v...)
	}
	for k, v := range m.rates {
		s.Rates[k] = append([]RatePoint(nil), v...)
	}
	s.Ready = len(m.lastDisks) > 0 && len(m.hist[m.lastDisks[0].Name]) > 0
	finalizeDiskDeriv(s.Disks, s.Rates)
	return s
}

// model 读 IOCTL_STORAGE_QUERY_PROPERTY 的 ProductIdString, 失败缓存空串(–)。
// 描述符偏移: VendorIdOffset@16, ProductIdOffset@20; 属性字符串有 ASCII 与
// UTF16LE 两种编码(部分厂商驱动混排), propString 双兼容。部分廉价驱动把
// product/revision/serial 错放进 vendor/product/revision 槽, 取 vendor/product
// 中较长者作型号, 两种驱动下都能拿到型号而非固件版本号。
func (m *Monitor) model(path string) string {
	if s, ok := m.models[path]; ok {
		return s
	}
	s := ""
	pp, perr := syscall.UTF16PtrFromString(path)
	h, err := windows.Handle(0), error(nil)
	if perr == nil {
		h, err = windows.CreateFile(pp, 0, fileShareRW, nil, openExisting, 0, 0)
	}
	if err == nil {
		query := [12]byte{} // StorageDeviceProperty(0)+StandardQuery(0)
		out := make([]byte, 1024)
		outLen := uint32(len(out))
		if err2 := windows.DeviceIoControl(h, ioctlStorageQueryProperty, &query[0], uint32(len(query)),
			&out[0], outLen, &outLen, nil); err2 == nil && outLen >= 48 {
			vend := propString(out, int(binary.LittleEndian.Uint32(out[16:20])))
			prod := propString(out, int(binary.LittleEndian.Uint32(out[20:24])))
			if len(prod) > len(vend) {
				s = prod
			} else {
				s = vend
			}
		}
		windows.CloseHandle(h)
	}
	m.models[path] = s
	return s
}

// propString 解码描述符缓冲 off 起的属性串: UTF16LE(字符高字节为 0)与纯
// ASCII 双兼容; 连续两个 0 为终止, 非可打印字符亦终止。
func propString(b []byte, off int) string {
	if off < 0 || off >= len(b) {
		return ""
	}
	var u []uint16
	for i := off; i < len(b); i++ {
		c := b[i]
		if c == 0 {
			if i+1 < len(b) && b[i+1] == 0 {
				break
			}
			continue // UTF16 高字节, 下一字节即下一字符
		}
		if c < 0x20 || c >= 0x7f {
			break
		}
		u = append(u, uint16(c))
	}
	return strings.TrimSpace(syscall.UTF16ToString(u))
}

// driveLettersByPhys 枚举盘符, 经卷 extents 映射到物理盘号 → "C: D:"。
func driveLettersByPhys() map[string]string {
	out := map[string]string{}
	for _, letter := range "CDEFGHIJKLMNOPQRSTUVWXYZ" {
		dos := string(letter) + ":"
		target, err := queryDosDevice(dos)
		if err != nil || target == "" {
			continue
		}
		// \Device\HarddiskVolumeN / LegacyLoopback 等: 直接开卷问 extents
		path := `\\.\` + dos
		pp, perr := syscall.UTF16PtrFromString(path)
		if perr != nil {
			continue
		}
		h, err := windows.CreateFile(pp, 0, fileShareRW, nil, openExisting, 0, 0)
		if err != nil {
			continue
		}
		buf := make([]byte, 64)
		outLen := uint32(len(buf))
		err = windows.DeviceIoControl(h, ioctlVolumeGetDiskExtents, nil, 0, &buf[0], outLen, &outLen, nil)
		windows.CloseHandle(h)
		if err != nil || outLen < 12 {
			continue // CD-ROM/无 extents: 跳过
		}
		diskNum := binary.LittleEndian.Uint32(buf[8:12]) // Extents[0].DiskNumber(偏移 8)
		name := "PhysicalDrive" + itoa(int(diskNum))
		out[name] = strings.TrimSpace(out[name] + " " + dos)
	}
	return out
}

const ERROR_FILE_NOT_FOUND = 2

func queryDosDevice(name string) (string, error) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, 512)
	n, err := windows.QueryDosDevice(p, &buf[0], uint32(len(buf)))
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", syscall.Errno(ERROR_FILE_NOT_FOUND)
	}
	return syscall.UTF16ToString(buf[:n]), nil
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}
