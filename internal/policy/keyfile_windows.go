// SPDX-License-Identifier: Apache-2.0

//go:build windows

package policy

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// checkKeyFilePerms walks the file's DACL. Every allow entry must name the
// current user, the file owner, SYSTEM or the Administrators group. A NULL DACL
// (everyone) or any other allow entry refuses the file. Deny entries grant
// nothing and are ignored.
func checkKeyFilePerms(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrKeyFile, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrKeyFile, path)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("%w: reading ACL: %v", ErrKeyFile, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("%w: reading owner: %v", ErrKeyFile, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("%w: reading DACL: %v", ErrKeyFile, err)
	}
	if dacl == nil {
		return fmt.Errorf("%w: %s has a NULL DACL (everyone can read it)", ErrKeyFilePerms, path)
	}
	allowed, err := allowedKeyFileSIDs(owner)
	if err != nil {
		return err
	}
	for _, sid := range allowedAceSIDs(dacl) {
		if !containsSID(allowed, sid) {
			return fmt.Errorf("%w: %s grants access to an account other than the owner", ErrKeyFilePerms, path)
		}
	}
	return nil
}

// allowedKeyFileSIDs lists the accounts that may hold access to a key file.
func allowedKeyFileSIDs(owner *windows.SID) ([]*windows.SID, error) {
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("%w: reading current user: %v", ErrKeyFile, err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, fmt.Errorf("%w: SYSTEM sid: %v", ErrKeyFile, err)
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, fmt.Errorf("%w: Administrators sid: %v", ErrKeyFile, err)
	}
	return []*windows.SID{tokenUser.User.Sid, owner, system, admins}, nil
}

// allowedAceSIDs returns the SID of every ACCESS_ALLOWED entry in the ACL.
func allowedAceSIDs(acl *windows.ACL) []*windows.SID {
	var out []*windows.SID
	off := unsafe.Sizeof(*acl)
	base := unsafe.Pointer(acl)
	for i := 0; i < int(acl.AceCount); i++ {
		hdr := (*windows.ACE_HEADER)(unsafe.Add(base, off))
		if hdr.AceType == windows.ACCESS_ALLOWED_ACE_TYPE {
			ace := (*windows.ACCESS_ALLOWED_ACE)(unsafe.Add(base, off))
			out = append(out, (*windows.SID)(unsafe.Add(unsafe.Pointer(ace), unsafe.Offsetof(ace.SidStart))))
		}
		if hdr.AceSize == 0 {
			break
		}
		off += uintptr(hdr.AceSize)
	}
	return out
}

func containsSID(list []*windows.SID, sid *windows.SID) bool {
	for _, s := range list {
		if s != nil && sid != nil && s.Equals(sid) {
			return true
		}
	}
	return false
}
