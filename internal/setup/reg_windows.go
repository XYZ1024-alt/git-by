//go:build windows

package setup

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	hkeyLocalMachine = uintptr(0x80000002)
	keyQueryValue    = uint32(0x0001)
	keySetValue      = uint32(0x0002)
	regExpandSZ      = uint32(2)

	errFileNotFound syscall.Errno = 2
	errAccessDenied syscall.Errno = 5

	hwndBroadcast   = uintptr(0xFFFF)
	wmSettingChange = uintptr(0x001A)
	smtoAbortIfHung = uintptr(0x0002)

	machineEnvSubKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	machinePathName  = `Path`
)

var (
	modAdvapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = modAdvapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = modAdvapi32.NewProc("RegSetValueExW")
	procRegCloseKey      = modAdvapi32.NewProc("RegCloseKey")
	modUser32            = syscall.NewLazyDLL("user32.dll")
	procSendMessageTOW   = modUser32.NewProc("SendMessageTimeoutW")
)

func updateSystemMachinePath(shimDir string, uninstall bool, dryRun bool) (TargetResult, error) {
	res := TargetResult{
		Kind: "system-path",
		Name: "Windows Machine PATH",
		Path: `HKLM\` + machineEnvSubKey + `\` + machinePathName,
	}

	access := keyQueryValue
	if !dryRun {
		access |= keySetValue
	}

	handle, err := openMachineEnvKey(access)
	if err != nil {
		return res, err
	}
	defer closeRegKey(handle)

	rawPath, err := queryRawRegString(handle, machinePathName)
	if err != nil {
		return res, fmt.Errorf("read Machine PATH: %w", err)
	}

	var updated string
	var changed bool
	if uninstall {
		updated, changed = RemoveWindowsPath(rawPath, shimDir)
	} else {
		updated, changed = PrependWindowsPath(rawPath, shimDir)
	}

	if !changed {
		res.Action = ActionSkipped
		if uninstall {
			res.Reason = "not present in Machine PATH"
		} else {
			res.Reason = "already first in Machine PATH"
		}
		return res, nil
	}

	if uninstall {
		res.Action = ActionRemoved
	} else {
		res.Action = ActionUpdated
	}

	if dryRun {
		return res, nil
	}

	if err := setRegExpandString(handle, machinePathName, updated); err != nil {
		return res, fmt.Errorf("write Machine PATH: %w", err)
	}
	broadcastEnvironmentChange()
	return res, nil
}

func openMachineEnvKey(access uint32) (uintptr, error) {
	subKeyPtr, err := syscall.UTF16PtrFromString(machineEnvSubKey)
	if err != nil {
		return 0, err
	}
	var handle uintptr
	r0, _, _ := procRegOpenKeyExW.Call(
		hkeyLocalMachine,
		uintptr(unsafe.Pointer(subKeyPtr)),
		0,
		uintptr(access),
		uintptr(unsafe.Pointer(&handle)),
	)
	runtime.KeepAlive(subKeyPtr)
	if r0 != 0 {
		errno := syscall.Errno(r0)
		if errno == errAccessDenied {
			return 0, fmt.Errorf("%w: re-run 'git by setup --system' from an Administrator terminal, or run 'git by setup' without --system to configure per-user shell profiles", ErrAccessDenied)
		}
		return 0, fmt.Errorf("open registry key HKLM\\%s: %w", machineEnvSubKey, errno)
	}
	return handle, nil
}

func closeRegKey(handle uintptr) {
	if handle != 0 {
		_, _, _ = procRegCloseKey.Call(handle)
	}
}

func queryRawRegString(handle uintptr, valueName string) (string, error) {
	namePtr, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return "", err
	}

	var valType uint32
	var byteLen uint32
	r0, _, _ := procRegQueryValueExW.Call(
		handle,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&valType)),
		0,
		uintptr(unsafe.Pointer(&byteLen)),
	)
	runtime.KeepAlive(namePtr)
	if r0 != 0 {
		errno := syscall.Errno(r0)
		if errno == errFileNotFound {
			return "", nil
		}
		return "", errno
	}
	if byteLen == 0 {
		return "", nil
	}

	buf := make([]uint16, (byteLen+1)/2+1)
	bufBytes := uint32(len(buf) * 2)
	r0, _, _ = procRegQueryValueExW.Call(
		handle,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&valType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bufBytes)),
	)
	runtime.KeepAlive(namePtr)
	if r0 != 0 {
		return "", syscall.Errno(r0)
	}
	return syscall.UTF16ToString(buf[:bufBytes/2]), nil
}

func setRegExpandString(handle uintptr, valueName, value string) error {
	namePtr, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return err
	}
	encoded, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	byteLen := uint32(len(encoded) * 2)
	r0, _, _ := procRegSetValueExW.Call(
		handle,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(regExpandSZ),
		uintptr(unsafe.Pointer(&encoded[0])),
		uintptr(byteLen),
	)
	runtime.KeepAlive(namePtr)
	runtime.KeepAlive(encoded)
	if r0 != 0 {
		errno := syscall.Errno(r0)
		if errno == errAccessDenied {
			return fmt.Errorf("%w: re-run 'git by setup --system' from an Administrator terminal", ErrAccessDenied)
		}
		return errno
	}
	return nil
}

func broadcastEnvironmentChange() {
	envPtr, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = procSendMessageTOW.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		5000,
		uintptr(unsafe.Pointer(&result)),
	)
	runtime.KeepAlive(envPtr)
}
