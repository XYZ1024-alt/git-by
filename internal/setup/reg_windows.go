//go:build windows

package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser  = uintptr(0x80000001)
	hkeyLocalMachine = uintptr(0x80000002)
	keyQueryValue    = uint32(0x0001)
	keySetValue      = uint32(0x0002)
	regExpandSZ      = uint32(2)

	errFileNotFound syscall.Errno = 2
	errAccessDenied syscall.Errno = 5
	errMoreData     syscall.Errno = 234

	hwndBroadcast   = uintptr(0xFFFF)
	wmSettingChange = uintptr(0x001A)
	smtoAbortIfHung = uintptr(0x0002)

	userEnvSubKey    = `Environment`
	machineEnvSubKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	envPathValueName = `Path`
)

var (
	modAdvapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegCreateKeyExW  = modAdvapi32.NewProc("RegCreateKeyExW")
	procRegQueryValueExW = modAdvapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = modAdvapi32.NewProc("RegSetValueExW")
	procRegCloseKey      = modAdvapi32.NewProc("RegCloseKey")
	modUser32            = syscall.NewLazyDLL("user32.dll")
	procSendMessageTOW   = modUser32.NewProc("SendMessageTimeoutW")
)

func updateWindowsUserPath(homeDir, shimDir string, lookup func(string) (string, bool), uninstall bool, dryRun bool) (TargetResult, error) {
	if pathFile := resolveWindowsUserPathFile(lookup); pathFile != "" {
		return updateFileBackedWindowsUserPath(pathFile, shimDir, uninstall, dryRun)
	}

	res := TargetResult{
		Kind: "user-path",
		Name: windowsUserPathName,
		Path: windowsUserPathRegPath,
	}

	if ok, skipReason := allowRealWindowsUserRegistry(homeDir, shimDir, lookup); !ok {
		res.Action = ActionSkipped
		res.Reason = skipReason
		return res, nil
	}

	access := keyQueryValue
	if !dryRun {
		access |= keySetValue
	}

	handle, keyExisted, err := openOrCreateUserEnvKey(access, !dryRun && !uninstall)
	if err != nil {
		return res, err
	}
	if handle != 0 {
		defer closeRegKey(handle)
	}

	var rawPath string
	if keyExisted && handle != 0 {
		rawPath, err = queryRawRegString(handle, envPathValueName)
		if err != nil {
			return res, fmt.Errorf("read User PATH: %w", err)
		}
	}

	updated, changed, action, reason := applyWindowsPathMutation(rawPath, shimDir, uninstall, "User PATH")
	res.Action = action
	res.Reason = reason
	if !changed || dryRun {
		return res, nil
	}

	if err := setRegExpandString(handle, envPathValueName, updated); err != nil {
		return res, fmt.Errorf("write User PATH: %w", err)
	}
	broadcastEnvironmentChange()
	return res, nil
}

func updateSystemMachinePath(shimDir string, lookup func(string) (string, bool), uninstall bool, dryRun bool) (TargetResult, error) {
	res := TargetResult{
		Kind: "system-path",
		Name: "Windows Machine PATH",
		Path: `HKLM\` + machineEnvSubKey + `\` + envPathValueName,
	}

	if isRegistrySkippedByEnv(lookup) {
		res.Action = ActionSkipped
		res.Reason = "skipped via " + SkipRegistryEnv
		return res, nil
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

	rawPath, err := queryRawRegString(handle, envPathValueName)
	if err != nil {
		return res, fmt.Errorf("read Machine PATH: %w", err)
	}

	updated, changed, action, reason := applyWindowsPathMutation(rawPath, shimDir, uninstall, "Machine PATH")
	res.Action = action
	res.Reason = reason
	if !changed || dryRun {
		return res, nil
	}

	if err := setRegExpandString(handle, envPathValueName, updated); err != nil {
		if errors.Is(err, errAccessDenied) {
			return res, fmt.Errorf("%w: re-run 'git by setup --system' from an Administrator terminal", ErrAccessDenied)
		}
		return res, fmt.Errorf("write Machine PATH: %w", err)
	}
	broadcastEnvironmentChange()
	return res, nil
}

// allowRealWindowsUserRegistry guards the host user's live HKCU\Environment\Path
// so unit tests and subprocess CLI/e2e tests using synthetic or temporary HOME /
// USERPROFILE / GIT_BY_HOME directories can never mutate the logged-in user's registry.
func allowRealWindowsUserRegistry(homeDir, shimDir string, lookup func(string) (string, bool)) (bool, string) {
	if isRegistrySkippedByEnv(lookup) {
		return false, "skipped via " + SkipRegistryEnv
	}
	if strings.TrimSpace(homeDir) == "" || strings.TrimSpace(shimDir) == "" {
		return false, "skipped in isolated environment"
	}
	if isUnderAnyTempDir(homeDir, lookup) || isUnderAnyTempDir(shimDir, lookup) {
		return false, "skipped in temporary directory"
	}
	realProfile, err := currentProcessUserProfileDir()
	if err != nil {
		return false, "skipped (host user profile unavailable)"
	}
	if !sameWindowsPathResolved(homeDir, realProfile) {
		return false, "skipped in isolated HOME"
	}
	return true, ""
}

func currentProcessUserProfileDir() (string, error) {
	tok, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer tok.Close()

	dir, err := tok.GetUserProfileDirectory()
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", errors.New("empty user profile directory")
	}
	return trimmed, nil
}

func isUnderAnyTempDir(target string, lookup func(string) (string, bool)) bool {
	candidates := []string{
		os.TempDir(),
		os.Getenv("TEMP"),
		os.Getenv("TMP"),
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		candidates = append(candidates, filepath.Join(localAppData, "Temp"))
	}
	if lookup != nil {
		if v, ok := lookup("TEMP"); ok {
			candidates = append(candidates, v)
		}
		if v, ok := lookup("TMP"); ok {
			candidates = append(candidates, v)
		}
	}

	targetForms := canonicalWindowsForms(target)
	for _, rawRoot := range candidates {
		root := strings.TrimSpace(rawRoot)
		if root == "" {
			continue
		}
		for _, rootForm := range canonicalWindowsForms(root) {
			for _, tf := range targetForms {
				if isWindowsSubpath(tf, rootForm) {
					return true
				}
			}
		}
	}
	return false
}

// canonicalWindowsForms returns both the cleaned absolute path and the symlink /
// 8.3-short-name resolved path (resolving the deepest existing ancestor when
// leaf directories do not exist yet, such as during --dry-run).
func canonicalWindowsForms(p string) []string {
	trimmed := strings.TrimSpace(strings.Trim(p, `"`))
	if trimmed == "" {
		return nil
	}
	abs := cleanAbs(trimmed)
	forms := []string{strings.TrimRight(abs, `\/`)}
	if resolved := resolveExistingAncestor(abs); resolved != "" {
		rTrim := strings.TrimRight(resolved, `\/`)
		if !strings.EqualFold(rTrim, forms[0]) {
			forms = append(forms, rTrim)
		}
	}
	return forms
}

func resolveExistingAncestor(absPath string) string {
	cur := absPath
	var tail []string
	for {
		if eval, err := filepath.EvalSymlinks(cur); err == nil {
			rebuilt := cleanAbs(eval)
			for i := len(tail) - 1; i >= 0; i-- {
				rebuilt = filepath.Join(rebuilt, tail[i])
			}
			return filepath.Clean(rebuilt)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func isWindowsSubpath(pathStr, rootStr string) bool {
	p := strings.TrimRight(filepath.Clean(pathStr), `\/`)
	r := strings.TrimRight(filepath.Clean(rootStr), `\/`)
	if p == "" || r == "" {
		return false
	}
	if strings.EqualFold(p, r) {
		return true
	}
	if len(p) > len(r) && strings.EqualFold(p[:len(r)], r) {
		sep := p[len(r)]
		return sep == '\\' || sep == '/'
	}
	return false
}

func sameWindowsPathResolved(a, b string) bool {
	formsA := canonicalWindowsForms(a)
	formsB := canonicalWindowsForms(b)
	for _, fa := range formsA {
		for _, fb := range formsB {
			if strings.EqualFold(fa, fb) {
				return true
			}
		}
	}
	if infoA, errA := os.Stat(a); errA == nil {
		if infoB, errB := os.Stat(b); errB == nil && os.SameFile(infoA, infoB) {
			return true
		}
	}
	return false
}

func openOrCreateUserEnvKey(access uint32, createIfMissing bool) (uintptr, bool, error) {
	subKeyPtr, err := syscall.UTF16PtrFromString(userEnvSubKey)
	if err != nil {
		return 0, false, err
	}
	var handle uintptr
	r0, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKeyPtr)),
		0,
		uintptr(access),
		uintptr(unsafe.Pointer(&handle)),
	)
	runtime.KeepAlive(subKeyPtr)
	if r0 == 0 {
		return handle, true, nil
	}
	errno := syscall.Errno(r0)
	if errno == errFileNotFound {
		if !createIfMissing {
			return 0, false, nil
		}
		var disp uint32
		rCreate, _, _ := procRegCreateKeyExW.Call(
			hkeyCurrentUser,
			uintptr(unsafe.Pointer(subKeyPtr)),
			0,
			0,
			0,
			uintptr(access),
			0,
			uintptr(unsafe.Pointer(&handle)),
			uintptr(unsafe.Pointer(&disp)),
		)
		runtime.KeepAlive(subKeyPtr)
		if rCreate != 0 {
			return 0, false, fmt.Errorf("create registry key HKCU\\%s: %w", userEnvSubKey, syscall.Errno(rCreate))
		}
		return handle, true, nil
	}
	return 0, false, fmt.Errorf("open registry key HKCU\\%s: %w", userEnvSubKey, errno)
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
			return 0, fmt.Errorf("%w: re-run 'git by setup --system' from an Administrator terminal, or run 'git by setup' without --system to configure per-user PATH and shell profiles", ErrAccessDenied)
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

	for attempt := 0; attempt < 3; attempt++ {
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
		runtime.KeepAlive(buf)
		if r0 == 0 {
			return syscall.UTF16ToString(buf[:bufBytes/2]), nil
		}
		errno := syscall.Errno(r0)
		if errno == errMoreData {
			byteLen = bufBytes
			continue
		}
		if errno == errFileNotFound {
			return "", nil
		}
		return "", errno
	}
	return "", errMoreData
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
		return syscall.Errno(r0)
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
