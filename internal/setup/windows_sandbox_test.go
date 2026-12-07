//go:build windows

package setup

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var procRegDeleteKeyW = modAdvapi32.NewProc("RegDeleteKeyW")

func TestWindowsRegistryIsolationGuard(t *testing.T) {
	realProfile, err := currentProcessUserProfileDir()
	if err != nil {
		t.Fatalf("currentProcessUserProfileDir failed: %v", err)
	}

	// 1. Overriding HOME and USERPROFILE in process env to t.TempDir() must STILL
	// be blocked by both temp-dir detection and process-token user profile verification.
	tempHome := filepath.Join(t.TempDir(), "fake-home")
	if err := os.MkdirAll(tempHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)

	if ok, reason := allowRealWindowsUserRegistry(tempHome, filepath.Join(tempHome, ".git-by", "shims"), os.LookupEnv); ok {
		t.Fatalf("expected temp HOME to be blocked from mutating live HKCU, got ok=true (reason=%q)", reason)
	}

	// 2. Non-TEMP synthetic directory (outside %TEMP%) that does not match the OS
	// logon token's real user profile directory must also be blocked!
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	syntheticNonTempHome := filepath.Join(cwd, ".synthetic-non-temp-home-do-not-create")
	if ok, reason := allowRealWindowsUserRegistry(syntheticNonTempHome, filepath.Join(syntheticNonTempHome, ".git-by", "shims"), makeLookup(nil)); ok {
		t.Fatalf("expected non-temp synthetic HOME %q (real=%q) to be blocked, got ok=true (reason=%q)", syntheticNonTempHome, realProfile, reason)
	}

	// 3. Real HOME paired with a temporary GIT_BY_HOME / shimDir must be blocked.
	tempShimDir := filepath.Join(t.TempDir(), "custom-git-by", "shims")
	if ok, reason := allowRealWindowsUserRegistry(realProfile, tempShimDir, makeLookup(nil)); ok {
		t.Fatalf("expected temp shimDir %q to be blocked, got ok=true (reason=%q)", tempShimDir, reason)
	}

	// 4. GIT_BY_SKIP_REGISTRY=1 blocks even when realProfile and non-temp shimDir match.
	realShimDir := filepath.Join(realProfile, ".git-by", "shims")
	skipEnv := makeLookup(map[string]string{SkipRegistryEnv: "1"})
	if ok, _ := allowRealWindowsUserRegistry(realProfile, realShimDir, skipEnv); ok {
		t.Fatalf("expected %s=1 to block live registry access", SkipRegistryEnv)
	}

	// 5. Real OS user profile + real non-temp shimDir without skip env is permitted.
	t.Setenv(SkipRegistryEnv, "")
	if ok, reason := allowRealWindowsUserRegistry(realProfile, realShimDir, makeLookup(nil)); !ok {
		t.Fatalf("expected real host user profile %q to be allowed, got ok=false (reason=%q)", realProfile, reason)
	}
}

func TestWindowsRegistryLowLevel_IsolatedScratchSubkey(t *testing.T) {
	subKey := fmt.Sprintf(`Software\git-by-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	subKeyPtr, err := syscall.UTF16PtrFromString(subKey)
	if err != nil {
		t.Fatal(err)
	}

	var handle uintptr
	var disp uint32
	r0, _, _ := procRegCreateKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKeyPtr)),
		0,
		0,
		0,
		uintptr(keyQueryValue|keySetValue),
		0,
		uintptr(unsafe.Pointer(&handle)),
		uintptr(unsafe.Pointer(&disp)),
	)
	runtime.KeepAlive(subKeyPtr)
	if r0 != 0 {
		t.Fatalf("RegCreateKeyExW scratch key HKCU\\%s failed: %v", subKey, syscall.Errno(r0))
	}
	t.Cleanup(func() {
		closeRegKey(handle)
		delPtr, err := syscall.UTF16PtrFromString(subKey)
		if err == nil {
			_, _, _ = procRegDeleteKeyW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(delPtr)))
			runtime.KeepAlive(delPtr)
		}
	})

	// Missing value returns ("", nil).
	gotEmpty, err := queryRawRegString(handle, "Path")
	if err != nil || gotEmpty != "" {
		t.Fatalf("expected empty string on missing value, got (%q, %v)", gotEmpty, err)
	}

	// Write unexpanded REG_EXPAND_SZ value including long path segments (>2KB) and read back verbatim.
	longSegment := `C:\` + strings.Repeat("long-dir-segment\\", 150) + "bin"
	want := `C:\Users\alice\.git-by\shims;%USERPROFILE%\AppData\Local\Microsoft\WindowsApps;` + longSegment
	if err := setRegExpandString(handle, "Path", want); err != nil {
		t.Fatalf("setRegExpandString failed: %v", err)
	}

	got, err := queryRawRegString(handle, "Path")
	if err != nil {
		t.Fatalf("queryRawRegString failed: %v", err)
	}
	if got != want {
		t.Fatalf("queryRawRegString mismatch:\ngotlen=%d wantlen=%d\ngot:  %q\nwant: %q", len(got), len(want), got, want)
	}
}

func assertPathHasAppContainerRX(t *testing.T, targetPath string, isDir bool) {
	t.Helper()
	sids := parseAppContainerSIDs()
	if len(sids) == 0 {
		t.Fatalf("parseAppContainerSIDs returned empty list")
	}
	defer freeWinSIDs(sids)

	pathPtr, err := syscall.UTF16PtrFromString(filepath.Clean(targetPath))
	if err != nil {
		t.Fatal(err)
	}
	var oldDacl *winACL
	var secDesc uintptr
	r0, _, _ := procGetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(seFileObject),
		uintptr(daclSecurityInformation),
		0,
		0,
		uintptr(unsafe.Pointer(&oldDacl)),
		0,
		uintptr(unsafe.Pointer(&secDesc)),
	)
	runtime.KeepAlive(pathPtr)
	if r0 != 0 {
		t.Fatalf("GetNamedSecurityInfoW(%s) failed: %v", targetPath, syscall.Errno(r0))
	}
	defer localFree(secDesc)

	reqInherit := uint8(0)
	if isDir {
		reqInherit = uint8(objectInheritAce | containerInheritAce)
	}
	for _, sid := range sids {
		if !daclHasReadExecute(oldDacl, sid, reqInherit) {
			t.Fatalf("path %s (isDir=%v) missing AppContainer Read+Execute ACE for SID", targetPath, isDir)
		}
	}
}

func TestWindowsAppContainerACLs_SetupIdempotencyProtectedDaclAndFailOpen(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	targetBin := filepath.Join(tmp, "bin", "git-by.exe")
	writeFakeExecutable(t, targetBin, "win-acl-binary")

	if _, err := Run(Options{
		HomeDir:    home,
		AppVersion: "1.0.4",
		TargetBin:  targetBin,
		LookupEnv:  makeLookup(nil),
		NoPath:     true,
		NoHooks:    true,
		GOOS:       "windows",
	}); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	baseDir := BaseDir(home, nil)
	shimDir := ShimDir(home, nil)
	shimPath := ShimBinaryPath(home, nil, "windows")

	assertPathHasAppContainerRX(t, baseDir, true)
	assertPathHasAppContainerRX(t, shimDir, true)
	assertPathHasAppContainerRX(t, shimPath, false)

	// Verify with icacls.exe when available on Windows host that S-1-15-2-1 / RX is visible.
	if icaclsExe, err := exec.LookPath("icacls.exe"); err == nil {
		out, err := exec.Command(icaclsExe, shimDir).CombinedOutput()
		if err != nil {
			t.Fatalf("icacls %s failed: %v\n%s", shimDir, err, string(out))
		}
		text := strings.ToUpper(string(out))
		if !strings.Contains(text, "(OI)") || !strings.Contains(text, "(CI)") || !strings.Contains(text, "(RX)") {
			t.Fatalf("expected (OI)(CI)(RX) in icacls output for %s, got:\n%s", shimDir, string(out))
		}
	}

	// Idempotent second call succeeds with zero error.
	if err := grantAppContainerReadExecute(shimDir); err != nil {
		t.Fatalf("second grantAppContainerReadExecute failed: %v", err)
	}

	// Verify SE_DACL_PROTECTED preservation on directories with inheritance disabled.
	protectedDir := filepath.Join(tmp, "protected-dir")
	if err := os.MkdirAll(protectedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if icaclsExe, err := exec.LookPath("icacls.exe"); err == nil {
		if out, err := exec.Command(icaclsExe, protectedDir, "/inheritance:d").CombinedOutput(); err != nil {
			t.Fatalf("icacls /inheritance:d failed: %v\n%s", err, string(out))
		}
		if err := grantAppContainerReadExecute(protectedDir); err != nil {
			t.Fatalf("grantAppContainerReadExecute on protected dir failed: %v", err)
		}
		assertPathHasAppContainerRX(t, protectedDir, true)

		protPtr, _ := syscall.UTF16PtrFromString(protectedDir)
		var dacl *winACL
		var sd uintptr
		r0, _, _ := procGetNamedSecurityInfoW.Call(
			uintptr(unsafe.Pointer(protPtr)),
			uintptr(seFileObject),
			uintptr(daclSecurityInformation),
			0, 0,
			uintptr(unsafe.Pointer(&dacl)),
			0,
			uintptr(unsafe.Pointer(&sd)),
		)
		runtime.KeepAlive(protPtr)
		if r0 != 0 {
			t.Fatalf("GetNamedSecurityInfoW protectedDir failed: %v", syscall.Errno(r0))
		}
		defer localFree(sd)
		if !isSecurityDescriptorDaclProtected(sd) {
			t.Fatalf("expected SE_DACL_PROTECTED to be preserved on %s", protectedDir)
		}
	}

	// Fail-open check on non-existent and empty paths.
	ensureSandboxExecuteACLs("", filepath.Join(tmp, "does-not-exist", "nope.exe"))
}
