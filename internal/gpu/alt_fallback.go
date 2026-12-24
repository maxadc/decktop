//go:build !linux && !windows

// 其他平台无 GPU 后端, 维持 nvidia-smi-only 行为。
package gpu

func newAltSource() altSource { return nil }

func altAvailable() bool { return false }
