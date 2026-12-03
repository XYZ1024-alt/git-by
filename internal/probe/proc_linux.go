//go:build linux

package probe

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"
)

const (
	linuxATClkTck      = 17
	linuxMaxStatBytes  = 16 * 1024
	linuxMaxCmdBytes   = 64 * 1024
	linuxMaxAuxvBytes  = 16 * 1024
	linuxDefaultClkTck = 100
)

var (
	linuxClkTckOnce sync.Once
	linuxClkTckVal  int64 = linuxDefaultClkTck
)

func linuxClockTicks() int64 {
	linuxClkTckOnce.Do(func() {
		data, err := readFileCapped("/proc/self/auxv", linuxMaxAuxvBytes)
		if err != nil {
			return
		}
		wordSize := int(unsafe.Sizeof(uintptr(0)))
		pairSize := wordSize * 2
		for off := 0; off+pairSize <= len(data); off += pairSize {
			var key, val uint64
			if wordSize == 8 {
				key = binary.NativeEndian.Uint64(data[off : off+8])
				val = binary.NativeEndian.Uint64(data[off+8 : off+16])
			} else {
				key = uint64(binary.NativeEndian.Uint32(data[off : off+4]))
				val = uint64(binary.NativeEndian.Uint32(data[off+4 : off+8]))
			}
			if key == 0 {
				break
			}
			if key == linuxATClkTck && val > 0 && val <= 1000000 {
				linuxClkTckVal = int64(val)
				return
			}
		}
	})
	return linuxClkTckVal
}

func readFileCapped(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func readLinuxProcess(pid int) (ProcessInfo, bool) {
	if pid <= 0 {
		return ProcessInfo{}, false
	}
	statPath := fmt.Sprintf("/proc/%d/stat", pid)
	rawStat, err := readFileCapped(statPath, linuxMaxStatBytes)
	if err != nil {
		return ProcessInfo{}, false
	}
	comm, ppid, startNano, ok := parseLinuxProcStat(string(rawStat), linuxClockTicks())
	if !ok {
		return ProcessInfo{}, false
	}

	var args []string
	if rawCmd, err := readFileCapped(fmt.Sprintf("/proc/%d/cmdline", pid), linuxMaxCmdBytes); err == nil {
		args = parseNulSeparatedArgs(rawCmd)
	}

	var exe string
	if target, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		exe = strings.TrimSuffix(target, " (deleted)")
	}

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

	selfInfo, hasSelf := readLinuxProcess(os.Getpid())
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

		info, ok := readLinuxProcess(pid)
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
