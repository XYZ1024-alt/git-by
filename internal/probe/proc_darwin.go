//go:build darwin

package probe

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	darwinCtlKern       = 1
	darwinKernProc      = 14
	darwinKernProcPID   = 1
	darwinKernProcArgs2 = 49
	darwinMaxArgsBytes  = 1 << 20 // 1 MiB safety cap
)

func darwinSysctl(mib []int32, out []byte) (int, syscall.Errno) {
	if len(mib) == 0 {
		return 0, syscall.EINVAL
	}
	var outPtr uintptr
	var outLen uintptr
	if len(out) > 0 {
		outPtr = uintptr(unsafe.Pointer(&out[0]))
		outLen = uintptr(len(out))
	}
	_, _, errno := syscall.Syscall6(
		syscall.SYS___SYSCTL,
		uintptr(unsafe.Pointer(&mib[0])),
		uintptr(len(mib)),
		outPtr,
		uintptr(unsafe.Pointer(&outLen)),
		0,
		0,
	)
	runtime.KeepAlive(mib)
	runtime.KeepAlive(out)
	return int(outLen), errno
}

func readDarwinProcArgs2(pid int) (string, []string) {
	mib := [3]int32{darwinCtlKern, darwinKernProcArgs2, int32(pid)}
	size, errno := darwinSysctl(mib[:], nil)
	if errno != 0 || size <= 4 || size > darwinMaxArgsBytes {
		return "", nil
	}
	// Allocate a small extra margin in case argv size grew slightly between calls.
	alloc := size + 256
	if alloc > darwinMaxArgsBytes {
		alloc = darwinMaxArgsBytes
	}
	buf := make([]byte, alloc)
	n, errno := darwinSysctl(mib[:], buf)
	if errno != 0 || n <= 4 {
		return "", nil
	}
	if n > len(buf) {
		n = len(buf)
	}
	return parseDarwinProcArgs2(buf[:n])
}

func readDarwinProcess(pid int) (ProcessInfo, bool) {
	if pid <= 0 {
		return ProcessInfo{}, false
	}
	mib := [4]int32{darwinCtlKern, darwinKernProc, darwinKernProcPID, int32(pid)}
	buf := make([]byte, darwinKinfoProcSize)
	n, errno := darwinSysctl(mib[:], buf)
	if errno != 0 || n < darwinKinfoProcSize {
		return ProcessInfo{}, false
	}
	parsedPID, ppid, comm, startNano, ok := parseDarwinKinfoProc(buf[:n])
	if !ok || parsedPID != pid {
		return ProcessInfo{}, false
	}

	exe, args := readDarwinProcArgs2(pid)
	name := comm
	if name == "" && exe != "" {
		name = filepath.Base(exe)
	}
	if name == "" && len(args) > 0 && args[0] != "" {
		name = filepath.Base(args[0])
	}

	return ProcessInfo{
		PID:               pid,
		PPID:              ppid,
		StartTimeUnixNano: startNano,
		Name:              name,
		Exe:               exe,
		Args:              args,
	}, true
}

// CollectProcessChain collects up to maxDepth ancestor processes starting from
// os.Getppid() (nearest parent first), stopping immediately on PID reuse.
func CollectProcessChain(maxDepth int) []ProcessInfo {
	if maxDepth <= 0 {
		return nil
	}

	selfInfo, hasSelf := readDarwinProcess(os.Getpid())
	pid := os.Getppid()
	if pid <= 0 && hasSelf {
		pid = selfInfo.PPID
	}

	chain := make([]ProcessInfo, 0, maxDepth)
	visited := make(map[int]struct{}, maxDepth+1)
	if selfPID := os.Getpid(); selfPID > 0 {
		visited[selfPID] = struct{}{}
	}

	prev := selfInfo
	hasPrev := hasSelf

	for pid > 0 && len(chain) < maxDepth {
		if _, seen := visited[pid]; seen {
			break
		}
		visited[pid] = struct{}{}

		info, ok := readDarwinProcess(pid)
		if !ok {
			break
		}
		if hasPrev && isPIDReused(prev, info) {
			break
		}
		chain = append(chain, info)
		prev = info
		hasPrev = true

		if info.PPID <= 0 || info.PPID == info.PID {
			break
		}
		pid = info.PPID
	}
	return chain
}
