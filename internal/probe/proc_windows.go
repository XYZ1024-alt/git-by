//go:build windows

package probe

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	winProcessVMRead                  = 0x0010
	winProcessQueryLimitedInformation = 0x1000
	winProcessBasicInformation        = 0
	winPEBProcessParametersOffset64   = 0x20
	winRTLCommandLineOffset64         = 0x70
	winMaxCommandLineBytes            = 64 * 1024
)

var (
	modKernel32                = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullProcessImageW = modKernel32.NewProc("QueryFullProcessImageNameW")
	procReadProcessMemory      = modKernel32.NewProc("ReadProcessMemory")
	modNtdll                   = syscall.NewLazyDLL("ntdll.dll")
	procNtQueryInformationProc = modNtdll.NewProc("NtQueryInformationProcess")
)

type winSnapEntry struct {
	ppid    uint32
	exeName string
}

type winProcessBasicInfo64 struct {
	Reserved1       uintptr
	PebBaseAddress  uintptr
	Reserved2       [2]uintptr
	UniqueProcessID uintptr
	Reserved3       uintptr
}

type winUnicodeString64 struct {
	Length        uint16
	MaximumLength uint16
	_             uint32
	Buffer        uint64
}

func snapshotWindowsProcesses() map[uint32]winSnapEntry {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(snap)

	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := syscall.Process32First(snap, &entry); err != nil {
		return nil
	}

	procs := make(map[uint32]winSnapEntry, 128)
	for {
		procs[entry.ProcessID] = winSnapEntry{
			ppid:    entry.ParentProcessID,
			exeName: syscall.UTF16ToString(entry.ExeFile[:]),
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		if err := syscall.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return procs
}

func queryFullProcessImageName(handle syscall.Handle) string {
	if err := procQueryFullProcessImageW.Find(); err != nil {
		return ""
	}
	for _, bufSize := range []uint32{1024, 32768} {
		buf := make([]uint16, bufSize)
		size := bufSize
		r1, _, _ := procQueryFullProcessImageW.Call(
			uintptr(handle),
			0,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
		)
		if r1 != 0 && size > 0 && int(size) <= len(buf) {
			return syscall.UTF16ToString(buf[:size])
		}
	}
	return ""
}

func readRemoteMemory(handle syscall.Handle, addr uintptr, dst []byte) bool {
	if addr == 0 || len(dst) == 0 {
		return false
	}
	if err := procReadProcessMemory.Find(); err != nil {
		return false
	}
	var bytesRead uintptr
	r1, _, _ := procReadProcessMemory.Call(
		uintptr(handle),
		addr,
		uintptr(unsafe.Pointer(&dst[0])),
		uintptr(len(dst)),
		uintptr(unsafe.Pointer(&bytesRead)),
	)
	return r1 != 0 && int(bytesRead) == len(dst)
}

func readWindowsCommandLine64(handle syscall.Handle) []string {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return nil
	}
	if err := procNtQueryInformationProc.Find(); err != nil {
		return nil
	}

	var pbi winProcessBasicInfo64
	var retLen uint32
	status, _, _ := procNtQueryInformationProc.Call(
		uintptr(handle),
		winProcessBasicInformation,
		uintptr(unsafe.Pointer(&pbi)),
		unsafe.Sizeof(pbi),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if status != 0 || pbi.PebBaseAddress == 0 {
		return nil
	}

	var procParamsPtr uint64
	procParamsBuf := unsafe.Slice((*byte)(unsafe.Pointer(&procParamsPtr)), unsafe.Sizeof(procParamsPtr))
	if !readRemoteMemory(handle, pbi.PebBaseAddress+winPEBProcessParametersOffset64, procParamsBuf) || procParamsPtr == 0 {
		return nil
	}

	var cmdUnicode winUnicodeString64
	cmdUnicodeBuf := unsafe.Slice((*byte)(unsafe.Pointer(&cmdUnicode)), unsafe.Sizeof(cmdUnicode))
	if !readRemoteMemory(handle, uintptr(procParamsPtr)+winRTLCommandLineOffset64, cmdUnicodeBuf) {
		return nil
	}
	if cmdUnicode.Length == 0 || cmdUnicode.Length%2 != 0 || int(cmdUnicode.Length) > winMaxCommandLineBytes || cmdUnicode.Buffer == 0 {
		return nil
	}

	u16Len := int(cmdUnicode.Length) / 2
	u16Buf := make([]uint16, u16Len)
	rawBytes := unsafe.Slice((*byte)(unsafe.Pointer(&u16Buf[0])), int(cmdUnicode.Length))
	if !readRemoteMemory(handle, uintptr(cmdUnicode.Buffer), rawBytes) {
		return nil
	}

	cmdStr := syscall.UTF16ToString(u16Buf)
	return splitWindowsCommandLine(cmdStr)
}

func queryWindowsProcessDetails(pid uint32) (startTimeNano int64, exePath string, args []string) {
	if pid == 0 {
		return 0, "", nil
	}
	canReadVM := true
	handle, err := syscall.OpenProcess(winProcessQueryLimitedInformation|winProcessVMRead, false, pid)
	if err != nil {
		canReadVM = false
		handle, err = syscall.OpenProcess(winProcessQueryLimitedInformation, false, pid)
		if err != nil {
			return 0, "", nil
		}
	}
	defer syscall.CloseHandle(handle)

	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err == nil {
		if creation.HighDateTime != 0 || creation.LowDateTime != 0 {
			startTimeNano = creation.Nanoseconds()
		}
	}

	exePath = queryFullProcessImageName(handle)
	if canReadVM {
		args = readWindowsCommandLine64(handle)
	}
	return startTimeNano, exePath, args
}

// CollectProcessChain collects up to maxDepth ancestor processes starting from
// os.Getppid() (nearest parent first), stopping immediately on PID reuse.
func CollectProcessChain(maxDepth int) []ProcessInfo {
	if maxDepth <= 0 {
		return nil
	}
	procs := snapshotWindowsProcesses()
	if len(procs) == 0 {
		return nil
	}

	selfPID := uint32(os.Getpid())
	selfStart, _, _ := queryWindowsProcessDetails(selfPID)
	prev := ProcessInfo{
		PID:               int(selfPID),
		StartTimeUnixNano: selfStart,
	}
	hasPrev := selfStart > 0

	var pid uint32
	if ppid := os.Getppid(); ppid > 0 {
		pid = uint32(ppid)
	} else if selfEntry, ok := procs[selfPID]; ok {
		pid = selfEntry.ppid
	}

	chain := make([]ProcessInfo, 0, maxDepth)
	visited := make(map[uint32]struct{}, maxDepth+1)
	visited[selfPID] = struct{}{}

	for pid != 0 && len(chain) < maxDepth {
		if _, seen := visited[pid]; seen {
			break
		}
		visited[pid] = struct{}{}

		entry, ok := procs[pid]
		if !ok {
			break
		}

		startNano, exePath, args := queryWindowsProcessDetails(pid)
		name := entry.exeName
		if name == "" && exePath != "" {
			name = filepath.Base(exePath)
		}

		info := ProcessInfo{
			PID:               int(pid),
			PPID:              int(entry.ppid),
			StartTimeUnixNano: startNano,
			Name:              name,
			Exe:               exePath,
			Args:              args,
		}
		if hasPrev && isPIDReused(prev, info) {
			break
		}
		chain = append(chain, info)
		prev = info
		hasPrev = true

		if entry.ppid == 0 || entry.ppid == pid {
			break
		}
		pid = entry.ppid
	}
	return chain
}
