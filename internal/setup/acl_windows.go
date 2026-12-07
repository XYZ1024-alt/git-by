//go:build windows

package setup

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	// Well-known Windows AppContainer capability SIDs required by sandboxed CLI
	// runners (e.g. agy Windows Terminal Sandbox, Codex Windows Sandbox).
	sidAllAppPackages           = "S-1-15-2-1"
	sidAllRestrictedAppPackages = "S-1-15-2-2"

	seFileObject                     = uint32(1)
	daclSecurityInformation          = uint32(0x00000004)
	protectedDaclSecurityInformation = uint32(0x80000000)
	seDaclProtected                  = uint16(0x1000)

	grantAccess             = uint32(1)
	noMultipleTrustee       = uint32(0)
	trusteeIsSid            = uint32(0)
	trusteeIsWellKnownGroup = uint32(5)
	noInheritance           = uint32(0x0)
	objectInheritAce        = uint32(0x1)
	containerInheritAce     = uint32(0x2)
	inheritOnlyAce          = uint8(0x8)
	accessAllowedAceType    = uint8(0x0)
	accessDeniedAceType     = uint8(0x1)

	// FILE_GENERIC_READ (0x00120089) | FILE_GENERIC_EXECUTE (0x001200A0) = 0x001200A9,
	// identical to icacls "(RX)" (Read & Execute) on NTFS files and directories.
	fileReadExecute = uint32(0x001200A9)
	genericRead     = uint32(0x80000000)
	genericExecute  = uint32(0x20000000)
)

var (
	procConvertStringSidToSidW       = modAdvapi32.NewProc("ConvertStringSidToSidW")
	procGetNamedSecurityInfoW        = modAdvapi32.NewProc("GetNamedSecurityInfoW")
	procSetEntriesInAclW             = modAdvapi32.NewProc("SetEntriesInAclW")
	procSetNamedSecurityInfoW        = modAdvapi32.NewProc("SetNamedSecurityInfoW")
	procGetSecurityDescriptorControl = modAdvapi32.NewProc("GetSecurityDescriptorControl")
	procGetAce                       = modAdvapi32.NewProc("GetAce")
	procEqualSid                     = modAdvapi32.NewProc("EqualSid")
	procIsValidSid                   = modAdvapi32.NewProc("IsValidSid")
)

// winACL mirrors the Win32 ACL header structure in winnt.h.
type winACL struct {
	AclRevision byte
	Sbz1        byte
	AclSize     uint16
	AceCount    uint16
	Sbz2        uint16
}

// aceHeader mirrors ACE_HEADER in winnt.h.
type aceHeader struct {
	AceType  byte
	AceFlags byte
	AceSize  uint16
}

// accessAllowedAce mirrors ACCESS_ALLOWED_ACE / ACCESS_DENIED_ACE in winnt.h.
type accessAllowedAce struct {
	Header   aceHeader
	Mask     uint32
	SidStart uint32
}

// trusteeW mirrors TRUSTEE_W in accctrl.h (32 bytes on 64-bit, 20 bytes on 32-bit).
type trusteeW struct {
	MultipleTrustee          *trusteeW
	MultipleTrusteeOperation uint32
	TrusteeForm              uint32
	TrusteeType              uint32
	Name                     uintptr // PSID allocated on the Win32 heap
}

// explicitAccessW mirrors EXPLICIT_ACCESS_W in accctrl.h (48 bytes on 64-bit, 32 bytes on 32-bit).
type explicitAccessW struct {
	AccessPermissions uint32
	AccessMode        uint32
	Inheritance       uint32
	Trustee           trusteeW
}

// ensureSandboxExecuteACLs best-effort grants Read & Execute permissions to
// ALL APPLICATION PACKAGES (S-1-15-2-1) and ALL RESTRICTED APPLICATION PACKAGES
// (S-1-15-2-2) on each existing non-symlink target path. Any ACL error is
// swallowed so filesystem/ACL quirks never fail `git by setup`.
func ensureSandboxExecuteACLs(paths ...string) {
	sids := parseAppContainerSIDs()
	if len(sids) == 0 {
		return
	}
	defer freeWinSIDs(sids)

	for _, p := range paths {
		_ = grantAppContainerReadExecuteWithSIDs(p, sids)
	}
}

func grantAppContainerReadExecute(path string) error {
	sids := parseAppContainerSIDs()
	if len(sids) == 0 {
		return nil
	}
	defer freeWinSIDs(sids)
	return grantAppContainerReadExecuteWithSIDs(path, sids)
}

func parseAppContainerSIDs() []uintptr {
	rawSIDs := []string{sidAllAppPackages, sidAllRestrictedAppPackages}
	out := make([]uintptr, 0, len(rawSIDs))
	for _, s := range rawSIDs {
		sid, err := convertStringSid(s)
		if err == nil && sid != 0 {
			out = append(out, sid)
		}
	}
	return out
}

func freeWinSIDs(sids []uintptr) {
	for _, sid := range sids {
		localFree(sid)
	}
}

func convertStringSid(sddl string) (uintptr, error) {
	ptr, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return 0, err
	}
	var sid uintptr
	r0, _, e1 := procConvertStringSidToSidW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&sid)),
	)
	runtime.KeepAlive(ptr)
	if r0 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return 0, e1
		}
		return 0, syscall.EINVAL
	}
	return sid, nil
}

func grantAppContainerReadExecuteWithSIDs(rawPath string, sids []uintptr) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || len(sids) == 0 {
		return nil
	}
	cleaned := cleanAbs(trimmed)

	info, err := os.Lstat(cleaned)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return err
	}

	inheritance := noInheritance
	requiredInheritFlags := uint8(0)
	if info.IsDir() {
		inheritance = objectInheritAce | containerInheritAce
		requiredInheritFlags = uint8(objectInheritAce | containerInheritAce)
	}

	pathPtr, err := syscall.UTF16PtrFromString(filepath.Clean(cleaned))
	if err != nil {
		return err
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
		return syscall.Errno(r0)
	}
	if secDesc != 0 {
		defer localFree(secDesc)
	}

	entries := make([]explicitAccessW, 0, len(sids))
	for _, sid := range sids {
		if daclHasReadExecute(oldDacl, sid, requiredInheritFlags) {
			continue
		}
		entries = append(entries, explicitAccessW{
			AccessPermissions: fileReadExecute,
			AccessMode:        grantAccess,
			Inheritance:       inheritance,
			Trustee: trusteeW{
				MultipleTrustee:          nil,
				MultipleTrusteeOperation: noMultipleTrustee,
				TrusteeForm:              trusteeIsSid,
				TrusteeType:              trusteeIsWellKnownGroup,
				Name:                     sid,
			},
		})
	}

	// Already configured for all AppContainer SIDs: skip writing DACL.
	if len(entries) == 0 {
		return nil
	}

	var newDacl uintptr
	rSetAcl, _, _ := procSetEntriesInAclW.Call(
		uintptr(len(entries)),
		uintptr(unsafe.Pointer(&entries[0])),
		uintptr(unsafe.Pointer(oldDacl)),
		uintptr(unsafe.Pointer(&newDacl)),
	)
	runtime.KeepAlive(entries)
	if rSetAcl != 0 {
		return syscall.Errno(rSetAcl)
	}
	if newDacl != 0 {
		defer localFree(newDacl)
	}

	secInfo := daclSecurityInformation
	if isSecurityDescriptorDaclProtected(secDesc) {
		secInfo |= protectedDaclSecurityInformation
	}

	rWrite, _, _ := procSetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(seFileObject),
		uintptr(secInfo),
		0,
		0,
		newDacl,
		0,
	)
	runtime.KeepAlive(pathPtr)
	if rWrite != 0 {
		return syscall.Errno(rWrite)
	}
	return nil
}

func isSecurityDescriptorDaclProtected(secDesc uintptr) bool {
	if secDesc == 0 {
		return false
	}
	var control uint16
	var revision uint32
	r0, _, _ := procGetSecurityDescriptorControl.Call(
		secDesc,
		uintptr(unsafe.Pointer(&control)),
		uintptr(unsafe.Pointer(&revision)),
	)
	return r0 != 0 && (control&seDaclProtected) != 0
}

func daclHasReadExecute(dacl *winACL, targetSid uintptr, requiredInherit uint8) bool {
	if dacl == nil || targetSid == 0 {
		return false
	}
	var grantedMask uint32
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *accessAllowedAce
		r0, _, _ := procGetAce.Call(
			uintptr(unsafe.Pointer(dacl)),
			uintptr(i),
			uintptr(unsafe.Pointer(&ace)),
		)
		if r0 == 0 || ace == nil {
			continue
		}
		if ace.Header.AceType != accessAllowedAceType && ace.Header.AceType != accessDeniedAceType {
			continue
		}
		aceSid := uintptr(unsafe.Pointer(&ace.SidStart))
		if !equalWinSid(aceSid, targetSid) {
			continue
		}
		if ace.Header.AceType == accessDeniedAceType {
			if ace.Mask&(fileReadExecute|genericRead|genericExecute) != 0 {
				return false
			}
			continue
		}
		// Must apply to the object itself (not inherit-only) and carry required inheritance flags.
		if ace.Header.AceFlags&inheritOnlyAce != 0 {
			continue
		}
		if (ace.Header.AceFlags & requiredInherit) != requiredInherit {
			continue
		}
		grantedMask |= ace.Mask
		if (grantedMask&fileReadExecute) == fileReadExecute ||
			(grantedMask&(genericRead|genericExecute)) == (genericRead|genericExecute) {
			return true
		}
	}
	return false
}

func equalWinSid(sidA, sidB uintptr) bool {
	if sidA == 0 || sidB == 0 {
		return false
	}
	v1, _, _ := procIsValidSid.Call(sidA)
	if v1 == 0 {
		return false
	}
	v2, _, _ := procIsValidSid.Call(sidB)
	if v2 == 0 {
		return false
	}
	eq, _, _ := procEqualSid.Call(sidA, sidB)
	return eq != 0
}

func localFree(ptr uintptr) {
	if ptr != 0 {
		_, _ = syscall.LocalFree(syscall.Handle(ptr))
	}
}
