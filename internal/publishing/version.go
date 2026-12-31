package publishing

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// CurrentFolder is the dirfd that makes FolderVersion read name as an ordinary path.
const CurrentFolder = -100 // AT_FDCWD

// The statx system call, which the standard library doesn't wrap. Offsets are into struct statx.
const (
	noFollow         = 0x100 // AT_SYMLINK_NOFOLLOW
	statxInode       = 0x100
	statxBirth       = 0x800
	statxSize        = 256
	offsetInode      = 32
	offsetBirth      = 80
	offsetBirthNanos = 88
)

var statxCall = map[string]uintptr{"amd64": 332, "arm64": 291}[runtime.GOARCH]

// FolderVersion tells one deploy of a site from the next: the folder's inode, which changes with every swap, and
// when it was made, because a filesystem gives a deleted folder's inode to the next new one.
func FolderVersion(dirfd int, name string) (string, error) {
	path, err := syscall.BytePtrFromString(name)
	if err != nil {
		return "", err
	}
	var stat [statxSize]byte
	if _, _, errno := syscall.Syscall6(statxCall, uintptr(dirfd), uintptr(unsafe.Pointer(path)), noFollow, statxInode|statxBirth, uintptr(unsafe.Pointer(&stat)), 0); errno != 0 {
		return "", os.NewSyscallError("statx", errno)
	}
	inode := fmt.Sprint(binary.NativeEndian.Uint64(stat[offsetInode:]))
	if binary.NativeEndian.Uint32(stat[:])&statxBirth == 0 {
		return inode, nil
	}
	return fmt.Sprintf("%s-%d.%09d", inode, binary.NativeEndian.Uint64(stat[offsetBirth:]), binary.NativeEndian.Uint32(stat[offsetBirthNanos:])), nil
}

// SameVersion compares a recorded version with a folder's. An older nook recorded only the inode; that still
// counts, so updating nook doesn't restart every app.
func SameVersion(recorded, version string) bool {
	inode, _, _ := strings.Cut(version, "-")
	return recorded == version || recorded == inode
}
