package agent

import (
	"context"
	"testing"
	"time"
)

func TestLocalSourceLiveCollection(t *testing.T) {
	s := NewLocalSource(200*time.Millisecond, 30)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f := s.FullFrame()
		if f.Disk != nil && f.Disk.Ready && f.Net != nil && f.Net.Ready {
			t.Logf("disk ready, disks=%d net ready ifaces=%d tcp=%d", len(f.Disk.Disks), len(f.Net.Ifaces), f.Net.TCP)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	f := s.FullFrame()
	t.Fatalf("2s 内未就绪: cpu=%v mem=%v disk=%+v net=%+v gpu=%+v",
		f.CPU != nil && f.CPU.Ready, f.Mem != nil && f.Mem.Ready, f.Disk, f.Net, f.GPU)
}
