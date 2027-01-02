//go:build windows

package osfile

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// NonBlock is nothing here: a directory entry on Windows is a file, a
// directory or a link, never a pipe or a device that an open could wait on.
// Callers still refuse whatever is not a regular file.
const NonBlock = 0

// Literals, not syscall.NewLazyDLL, which would be init work. Both are
// system libraries that every process has loaded, so no search path is
// involved.
var (
	kernel32 = syscall.LazyDLL{Name: "kernel32.dll"}
	advapi32 = syscall.LazyDLL{Name: "advapi32.dll"}
)

const (
	errLockViolation    syscall.Errno = 33
	errSharingViolation syscall.Errno = 32

	lockfileFailImmediately = 1
	lockfileExclusive       = 2

	seFileObject          = 1
	ownerInformation      = 1
	daclInformation       = 4
	protectedInformation  = 0x80000000
	aceAllowed            = 0
	aceDenied             = 1
	sidSystem             = "S-1-5-18"
	sidAdministrators     = "S-1-5-32-544"
	sidCreatorOwner       = "S-1-3-0"
	sidOwnerRights        = "S-1-3-4"
	createNoWindow        = 0x08000000
	reparseNameSurrogate  = 0x20000000 // the tag stands for another path
	fileAttributeTagInfo  = 9
	securityDescriptorRev = 1
)

// OpenNoFollow is os.OpenFile that refuses a symlink or a junction at the
// last element of path. The link itself is opened and the open handle is
// looked at, so nothing can change in between; the error is ErrSymlink.
func OpenNoFollow(path string, flag int, perm fs.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.FILE_FLAG_OPEN_REPARSE_POINT, perm)
	if err != nil {
		return nil, err
	}
	link, err := isLink(f)
	if err == nil && link {
		err = ErrSymlink
	}
	if err != nil {
		f.Close()
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return f, nil
}

// isLink reports whether the handle is a link and not a file. Other reparse
// points, such as a deduplicated file, hold their own content.
func isLink(f *os.File) (bool, error) {
	var info struct{ attributes, tag uint32 }
	r, _, e := kernel32.NewProc("GetFileInformationByHandleEx").Call(f.Fd(), fileAttributeTagInfo,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		// Not a file on a disk: a device such as NUL, never a link. The
		// callers refuse it for not being a regular file.
		if t, err := syscall.GetFileType(syscall.Handle(f.Fd())); err == nil && t != syscall.FILE_TYPE_DISK {
			return false, nil
		}
		return false, e
	}
	return info.attributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 && info.tag&reparseNameSurrogate != 0, nil
}

// OwnerOnly reports whether path is private to this user. fi is not used:
// Go's mode bits say nothing about access here.
func OwnerOnly(path string, _ fs.FileInfo) bool { return private(path) }

// PrivateDir is OwnerOnly for a directory.
func PrivateDir(dir string, _ fs.FileInfo) bool { return private(dir) }

// Mine reports whether path belongs to this user, or to Administrators, the
// owner Windows gives what an elevated process creates.
func Mine(path string, _ fs.FileInfo) bool {
	me, err := currentUser()
	if err != nil {
		return false
	}
	owner, _, err := access(path)
	return err == nil && (owner == me || owner == sidAdministrators)
}

// private reads the owner and the access list of path. Anything that cannot
// be read or is not understood counts as not private.
func private(path string) bool {
	me, err := currentUser()
	if err != nil {
		return false
	}
	owner, granted, err := access(path)
	if err != nil || (owner != me && owner != sidAdministrators) {
		return false
	}
	for _, sid := range granted {
		switch sid {
		case me, sidSystem, sidAdministrators, sidCreatorOwner, sidOwnerRights:
		default:
			return false
		}
	}
	return true
}

var errAccessList = errors.New("the access list cannot be read")

// access returns the owner of path and every account its access list grants
// something, now or to what is created below it.
func access(path string) (owner string, granted []string, err error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", nil, err
	}
	var ownerSID *syscall.SID
	var acl, sd unsafe.Pointer
	r, _, _ := advapi32.NewProc("GetNamedSecurityInfoW").Call(uintptr(unsafe.Pointer(name)), seFileObject,
		ownerInformation|daclInformation, uintptr(unsafe.Pointer(&ownerSID)), 0, uintptr(unsafe.Pointer(&acl)), 0,
		uintptr(unsafe.Pointer(&sd)))
	if r != 0 {
		return "", nil, syscall.Errno(r)
	}
	defer syscall.LocalFree(syscall.Handle(uintptr(sd))) //nolint:errcheck
	if ownerSID == nil || acl == nil {
		return "", nil, errAccessList // no list at all grants everyone everything
	}
	if owner, err = ownerSID.String(); err != nil {
		return "", nil, err
	}
	count := *(*uint16)(unsafe.Add(acl, 4))
	getAce := advapi32.NewProc("GetAce")
	for i := range uintptr(count) {
		var ace unsafe.Pointer
		if ok, _, e := getAce.Call(uintptr(acl), i, uintptr(unsafe.Pointer(&ace))); ok == 0 {
			return "", nil, e
		}
		switch *(*byte)(ace) {
		case aceDenied:
			continue
		case aceAllowed:
			sid, err := (*syscall.SID)(unsafe.Add(ace, 8)).String()
			if err != nil {
				return "", nil, err
			}
			granted = append(granted, sid)
		default: // conditional and object entries: nothing in a home has them
			return "", nil, errAccessList
		}
	}
	return owner, granted, nil
}

func currentUser() (string, error) {
	t, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer t.Close()
	u, err := t.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String()
}

// MakePrivate replaces the access list of the directory dir with one that
// grants this user, Administrators and SYSTEM full control, takes nothing
// from the directory above, and passes on to what is created inside.
func MakePrivate(dir string) error {
	me, err := currentUser()
	if err != nil {
		return err
	}
	name, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sddl, err := syscall.UTF16PtrFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + me + ")")
	if err != nil {
		return err
	}
	var sd unsafe.Pointer
	if ok, _, e := advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW").Call(
		uintptr(unsafe.Pointer(sddl)), securityDescriptorRev, uintptr(unsafe.Pointer(&sd)), 0); ok == 0 {
		return e
	}
	defer syscall.LocalFree(syscall.Handle(uintptr(sd))) //nolint:errcheck
	var present, defaulted int32
	var acl unsafe.Pointer
	if ok, _, e := advapi32.NewProc("GetSecurityDescriptorDacl").Call(uintptr(sd), uintptr(unsafe.Pointer(&present)),
		uintptr(unsafe.Pointer(&acl)), uintptr(unsafe.Pointer(&defaulted))); ok == 0 {
		return e
	}
	if r, _, _ := advapi32.NewProc("SetNamedSecurityInfoW").Call(uintptr(unsafe.Pointer(name)), seFileObject,
		daclInformation|protectedInformation, 0, 0, uintptr(acl), 0); r != 0 {
		return &fs.PathError{Op: "set access", Path: dir, Err: syscall.Errno(r)}
	}
	return nil
}

// mkdirPrivate makes the missing directories. Under a user's own profile
// they are private already, by what they take over from it; elsewhere, such
// as D:\state, the topmost new one is closed before anything is put in it.
func mkdirPrivate(dir string) error {
	if _, err := os.Lstat(dir); err == nil {
		return os.MkdirAll(dir, 0o700) // its error when dir is a file
	}
	top := dir
	for {
		up := filepath.Dir(top)
		if _, err := os.Lstat(up); err == nil || up == top {
			break
		}
		top = up
	}
	err := os.Mkdir(top, 0o700)
	if err == nil && !private(top) {
		err = MakePrivate(top)
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return os.MkdirAll(dir, 0o700)
}

// Executable reports whether fi, the FileInfo of path, is a regular file
// that Windows runs as a program.
func Executable(path string, fi fs.FileInfo) bool {
	return fi.Mode().IsRegular() && strings.EqualFold(filepath.Ext(path), ".exe")
}

// renameFor is how long Rename keeps trying.
const renameFor = 250 * time.Millisecond

// Rename is os.Rename, tried again for a moment while another process has
// either file open. Windows refuses to replace an open file, and the hook,
// the dashboard and a command can read one state file at the same time.
func Rename(oldpath, newpath string) error {
	end := time.Now().Add(renameFor)
	for wait := time.Millisecond; ; wait = min(2*wait, 20*time.Millisecond) {
		err := os.Rename(oldpath, newpath)
		if err == nil || !inUse(err) || !time.Now().Before(end) {
			return err
		}
		time.Sleep(wait)
	}
}

func inUse(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errSharingViolation) || errors.Is(err, errLockViolation)
}

// lockRange is the locked byte: an offset no file of watchdeck's reaches.
func lockRange() *syscall.Overlapped { return &syscall.Overlapped{OffsetHigh: 0x7fffffff} }

// TryLock takes an exclusive lock on f (LockFileEx) if it is free. The
// system drops the lock when the process exits, however it exits.
func TryLock(f *os.File) (ok bool, err error) {
	return lockFile(f, lockfileExclusive|lockfileFailImmediately)
}

// Lock takes the same lock and waits for it as long as it takes.
func Lock(f *os.File) error {
	_, err := lockFile(f, lockfileExclusive)
	return err
}

func lockFile(f *os.File, how uintptr) (bool, error) {
	r, _, e := kernel32.NewProc("LockFileEx").Call(f.Fd(), how, 0, 1, 0, uintptr(unsafe.Pointer(lockRange())))
	switch {
	case r != 0:
		return true, nil
	case errors.Is(e, errLockViolation) || errors.Is(e, syscall.ERROR_IO_PENDING):
		return false, nil
	}
	return false, e
}

// Unlock drops the lock on f.
func Unlock(f *os.File) {
	_, _, _ = kernel32.NewProc("UnlockFileEx").Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(lockRange())))
}

// Detached makes a child outlive this process and its console: no window,
// and a process group of its own, so that Ctrl+C here does not reach it.
func Detached() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: createNoWindow | syscall.CREATE_NEW_PROCESS_GROUP}
}

// ID names the file or directory at path (a link itself, not where it
// points) by its volume and file index.
//
// It is read here and now. os.SameFile on Windows reads it from the path at
// the time of the comparison, which a rename in between makes wrong.
func ID(path string) (FileID, bool) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return FileID{}, false
	}
	h, err := syscall.CreateFile(name, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return FileID{}, false
	}
	defer syscall.CloseHandle(h) //nolint:errcheck
	var d syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(h, &d) != nil {
		return FileID{}, false
	}
	return FileID{uint64(d.VolumeSerialNumber), uint64(d.FileIndexHigh)<<32 | uint64(d.FileIndexLow)}, true
}

// PassPipe lets the child cmd write to w and returns the number the child
// opens it by (os.NewFile): the handle itself, which the child inherits.
// It sets cmd.SysProcAttr, or adds to it.
func PassPipe(cmd *exec.Cmd, w *os.File) (uintptr, error) {
	h := syscall.Handle(w.Fd())
	if err := syscall.SetHandleInformation(h, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
		return 0, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, h)
	return uintptr(h), nil
}

// SyncDir does nothing: Windows gives no way to flush a directory without
// rights to the whole volume, and NTFS keeps renames in its journal. The
// file's own content is flushed before the rename, as elsewhere.
func SyncDir(string) error { return nil }
