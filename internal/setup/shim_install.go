package setup

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const oldWinShimPrefix = ".git.exe.old"

// shimFS abstracts the minimal filesystem operations needed so Windows
// rename-aside locking paths can be unit tested deterministically on any OS.
type shimFS struct {
	symlink func(oldname, newname string) error
	rename  func(oldpath, newpath string) error
	remove  func(name string) error
	nowNano func() int64
}

var defaultShimFS = shimFS{
	symlink: os.Symlink,
	rename:  os.Rename,
	remove:  os.Remove,
	nowNano: func() int64 { return time.Now().UnixNano() },
}

func installShim(
	fs shimFS,
	shimDir string,
	shimPath string,
	versionPath string,
	targetBin string,
	appVersion string,
	goos string,
	dryRun bool,
) (TargetResult, error) {
	res := TargetResult{
		Kind: "shim",
		Name: "git shim",
		Path: shimPath,
	}

	if _, err := os.Stat(targetBin); err != nil {
		return res, fmt.Errorf("target git-by binary %q is not accessible: %w", targetBin, err)
	}

	if goos == "windows" {
		return installWindowsShim(fs, shimDir, shimPath, versionPath, targetBin, appVersion, dryRun)
	}
	return installUnixShim(fs, shimDir, shimPath, versionPath, targetBin, appVersion, dryRun)
}

func installUnixShim(
	fs shimFS,
	shimDir string,
	shimPath string,
	versionPath string,
	targetBin string,
	appVersion string,
	dryRun bool,
) (TargetResult, error) {
	res := TargetResult{
		Kind: "shim",
		Name: "git shim",
		Path: shimPath,
	}

	existed := false
	linkMatches := false
	if info, err := os.Lstat(shimPath); err == nil {
		existed = true
		if info.Mode()&os.ModeSymlink != 0 {
			if currentTarget, err := os.Readlink(shimPath); err == nil && currentTarget == targetBin {
				linkMatches = true
			}
		} else if runtime.GOOS == "windows" {
			// Cross-OS test fallback on Windows hosts without symlink privilege.
			if same, err := filesHaveSameContent(shimPath, targetBin); err == nil && same {
				linkMatches = true
			}
		}
	}

	versionMatches := versionStampMatches(versionPath, appVersion)
	if linkMatches && versionMatches {
		res.Action = ActionSkipped
		res.Reason = "already up to date"
		return res, nil
	}

	if existed {
		res.Action = ActionUpdated
	} else {
		res.Action = ActionInstalled
	}
	if linkMatches {
		res.Reason = "updated version stamp"
	} else {
		res.Reason = "symlink -> " + targetBin
	}

	if dryRun {
		return res, nil
	}

	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		return res, fmt.Errorf("create shim directory %q: %w", shimDir, err)
	}

	if !linkMatches {
		tmpPath := filepath.Join(shimDir, fmt.Sprintf(".git.tmp.%d.%d", os.Getpid(), fs.nowNano()))
		if err := fs.symlink(targetBin, tmpPath); err != nil {
			// On Unix hosts symlink failure is a real error. Only allow copy
			// fallback when running cross-OS unit tests on a Windows host that
			// lacks symlink privilege.
			if runtime.GOOS != "windows" {
				return res, fmt.Errorf("create shim symlink %q -> %q: %w", shimPath, targetBin, err)
			}
			if copyErr := copyFileAtomicStage(targetBin, tmpPath); copyErr != nil {
				return res, fmt.Errorf("create shim symlink (%v) and fallback copy (%w)", err, copyErr)
			}
			res.Reason = "copy <- " + targetBin
		}
		if err := fs.rename(tmpPath, shimPath); err != nil {
			_ = fs.remove(tmpPath)
			return res, fmt.Errorf("atomically install shim %q: %w", shimPath, err)
		}
	}

	if err := writeVersionStamp(versionPath, appVersion); err != nil {
		return res, err
	}
	return res, nil
}

func installWindowsShim(
	fs shimFS,
	shimDir string,
	shimPath string,
	versionPath string,
	targetBin string,
	appVersion string,
	dryRun bool,
) (TargetResult, error) {
	res := TargetResult{
		Kind: "shim",
		Name: "git shim",
		Path: shimPath,
	}

	if !dryRun {
		sweepOldWindowsShims(fs, shimDir)
	}

	existed := false
	upToDate := false
	replacedSymlink := false
	if info, err := os.Lstat(shimPath); err == nil {
		existed = true
		if info.Mode()&os.ModeSymlink != 0 {
			// Legacy NTFS symlink shims fail with ERROR_NO_ASSOCIATION inside
			// Windows AppContainer sandboxes; always upgrade them to standalone binary copies.
			replacedSymlink = true
		} else if same, err := filesHaveSameContent(shimPath, targetBin); err == nil && same {
			upToDate = true
		}
	}

	versionMatches := versionStampMatches(versionPath, appVersion)
	if upToDate && versionMatches {
		res.Action = ActionSkipped
		res.Reason = "already up to date"
		return res, nil
	}

	if existed {
		res.Action = ActionUpdated
	} else {
		res.Action = ActionInstalled
	}

	if dryRun {
		switch {
		case replacedSymlink:
			res.Reason = "replace legacy symlink with copy <- " + targetBin
		case !upToDate:
			res.Reason = "copy <- " + targetBin
		default:
			res.Reason = "updated version stamp"
		}
		return res, nil
	}

	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		return res, fmt.Errorf("create shim directory %q: %w", shimDir, err)
	}

	if !upToDate {
		tmpPath := filepath.Join(shimDir, fmt.Sprintf(".git.exe.tmp.%d.%d", os.Getpid(), fs.nowNano()))
		if copyErr := copyFileAtomicStage(targetBin, tmpPath); copyErr != nil {
			return res, fmt.Errorf("copy git-by binary to shim staging file: %w", copyErr)
		}
		if replacedSymlink {
			res.Reason = "replaced legacy symlink with copy <- " + targetBin
		} else {
			res.Reason = "copy <- " + targetBin
		}

		renamedAside, err := replaceWithRenameAside(fs, tmpPath, shimPath, shimDir)
		if err != nil {
			_ = fs.remove(tmpPath)
			return res, fmt.Errorf("install windows shim %q: %w", shimPath, err)
		}
		if renamedAside {
			res.Reason += " (renamed in-use shim aside)"
		}
	} else {
		res.Reason = "updated version stamp"
	}

	if err := writeVersionStamp(versionPath, appVersion); err != nil {
		return res, err
	}
	return res, nil
}

func uninstallShim(
	fs shimFS,
	shimDir string,
	shimPath string,
	versionPath string,
	goos string,
	dryRun bool,
) (TargetResult, error) {
	res := TargetResult{
		Kind: "shim",
		Name: "git shim",
		Path: shimPath,
	}

	if goos == "windows" && !dryRun {
		sweepOldWindowsShims(fs, shimDir)
	}

	_, shimErr := os.Lstat(shimPath)
	shimExists := shimErr == nil
	_, verErr := os.Stat(versionPath)
	verExists := verErr == nil

	if !shimExists && !verExists {
		res.Action = ActionSkipped
		res.Reason = "not installed"
		return res, nil
	}

	res.Action = ActionRemoved
	if dryRun {
		return res, nil
	}

	if shimExists {
		if err := fs.remove(shimPath); err != nil {
			if goos != "windows" {
				return res, fmt.Errorf("remove shim %q: %w", shimPath, err)
			}
			// On Windows, a running shims/git.exe holds a sharing lock against
			// deletion, but NTFS permits renaming it aside so git.exe vanishes
			// from the shim directory immediately.
			aside := nextAsidePath(shimDir, fs.nowNano())
			if renameErr := fs.rename(shimPath, aside); renameErr != nil {
				return res, fmt.Errorf("remove shim %q (%v) and rename aside (%w)", shimPath, err, renameErr)
			}
			res.Reason = "renamed aside while in use"
		}
	}

	if verExists {
		if err := fs.remove(versionPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, fmt.Errorf("remove shim version file %q: %w", versionPath, err)
		}
	}

	return res, nil
}

// replaceWithRenameAside moves tmpPath to dstPath. If a direct rename fails
// (for example because Windows holds a sharing lock on a currently executing
// shims/git.exe), it renames dstPath aside to .git.exe.old.<pid>.<ns> first
// and then renames tmpPath into place.
func replaceWithRenameAside(fs shimFS, tmpPath, dstPath, shimDir string) (bool, error) {
	if err := fs.rename(tmpPath, dstPath); err == nil {
		return false, nil
	}

	if _, statErr := os.Lstat(dstPath); errors.Is(statErr, os.ErrNotExist) {
		// Destination does not exist yet, so retry direct rename to surface the
		// underlying error directly.
		return false, fs.rename(tmpPath, dstPath)
	}

	asidePath := nextAsidePath(shimDir, fs.nowNano())
	if err := fs.rename(dstPath, asidePath); err != nil {
		return false, fmt.Errorf("rename active shim aside to %q: %w", asidePath, err)
	}

	if err := fs.rename(tmpPath, dstPath); err != nil {
		// Best-effort rollback so the user is never left without a shim.
		_ = fs.rename(asidePath, dstPath)
		return false, fmt.Errorf("move staged shim into place: %w", err)
	}

	// Best-effort cleanup: succeeds immediately if nothing holds a lock on asidePath,
	// otherwise the next setup/uninstall invocation sweeps it away.
	_ = fs.remove(asidePath)
	return true, nil
}

func sweepOldWindowsShims(fs shimFS, shimDir string) {
	entries, err := os.ReadDir(shimDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasPrefix(strings.ToLower(entry.Name()), oldWinShimPrefix) {
			_ = fs.remove(filepath.Join(shimDir, entry.Name()))
		}
	}
}

func nextAsidePath(shimDir string, nano int64) string {
	return filepath.Join(shimDir, fmt.Sprintf("%s.%d.%d", oldWinShimPrefix, os.Getpid(), nano))
}

func copyFileAtomicStage(srcPath, tmpDstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.OpenFile(tmpDstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpDstPath)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpDstPath)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpDstPath)
		return err
	}
	return nil
}

func filesHaveSameContent(a, b string) (bool, error) {
	infoA, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	infoB, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	if os.SameFile(infoA, infoB) {
		return true, nil
	}
	if infoA.Size() != infoB.Size() {
		return false, nil
	}
	hashA, err := fileSHA256(a)
	if err != nil {
		return false, err
	}
	hashB, err := fileSHA256(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(hashA[:], hashB[:]), nil
}

func fileSHA256(path string) ([32]byte, error) {
	var sum [32]byte
	f, err := os.Open(path)
	if err != nil {
		return sum, err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return sum, err
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

func readVersionStamp(versionPath string) string {
	data, err := os.ReadFile(versionPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func versionStampMatches(versionPath, appVersion string) bool {
	want := strings.TrimSpace(appVersion)
	if want == "" {
		return true
	}
	return readVersionStamp(versionPath) == want
}

func writeVersionStamp(versionPath, appVersion string) error {
	want := strings.TrimSpace(appVersion)
	if want == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(versionPath), 0o755); err != nil {
		return fmt.Errorf("create version file directory: %w", err)
	}
	if err := os.WriteFile(versionPath, []byte(want+"\n"), 0o644); err != nil {
		return fmt.Errorf("write shim version file %q: %w", versionPath, err)
	}
	return nil
}
