package store

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Create the directory with a protected, user-only DACL. SQLite-created
// journals and shared memory inherit it, unlike Unix mode bits on Windows.
func makePrivateDir(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(name, &sa); !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	return nil
}

func privateMode(path string, info os.FileInfo, _ os.FileMode) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	return privateDescriptor(sd, info.IsDir())
}

func privateDescriptor(sd *windows.SECURITY_DESCRIPTOR, dir bool) (bool, error) {
	if sd == nil {
		return false, nil
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false, err
	}
	// An owner can rewrite the DACL. Elevated processes may create objects
	// owned by their token's default owner instead of their user SID.
	if !owner.Equals(user.User.Sid) {
		defaultOwner, err := tokenOwner(token)
		if err != nil || defaultOwner == nil || !owner.Equals(defaultOwner) {
			return false, err
		}
	}
	if dir {
		control, _, err := sd.Control()
		if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			return false, err
		}
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		return false, err
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		return false, err
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return false, nil
	}
	const inherit = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	const restricted = windows.INHERIT_ONLY_ACE | windows.NO_PROPAGATE_INHERIT_ACE
	if dir && (ace.Header.AceFlags&inherit != inherit || ace.Header.AceFlags&restricted != 0) {
		return false, nil
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	return sid.Equals(user.User.Sid), nil
}

func tokenOwner(token windows.Token) (*windows.SID, error) {
	// TOKEN_OWNER starts with a pointer to the SID in the same buffer.
	var size uint32
	if err := windows.GetTokenInformation(token, windows.TokenOwner, nil, 0, &size); err != windows.ERROR_INSUFFICIENT_BUFFER {
		return nil, err
	}
	buf := make([]byte, size)
	if err := windows.GetTokenInformation(token, windows.TokenOwner, &buf[0], size, &size); err != nil {
		return nil, err
	}
	return *(**windows.SID)(unsafe.Pointer(&buf[0])), nil
}

// Windows does not support syncing a directory with File.Sync.
func syncDir(string) error { return nil }

func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{})
}
