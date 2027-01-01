package publishing

import (
	"encoding/binary"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

// CurrentFolder is the dirfd that makes FolderVersion read name as an ordinary path.
const CurrentFolder = -100 // AT_FDCWD

const (
	readGeneration  = 0x80087601 // FS_IOC_GETVERSION, on 64-bit Linux
	generationBytes = 8          // the request's size; the kernel fills in the first four
)

// FolderVersion tells one deploy of a site from the next: the folder's inode, which changes with every swap, and
// the inode's generation, because a filesystem gives a deleted folder's inode to the next new one. A filesystem
// that doesn't give generations, as in a container, gives the folder's handle.
func FolderVersion(dirfd int, name string) (string, error) {
	fd, err := syscall.Openat(dirfd, name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer syscall.Close(fd)
	var stat syscall.Stat_t
	if err := syscall.Fstat(fd, &stat); err != nil {
		return "", err
	}
	var generation [generationBytes]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), readGeneration, uintptr(unsafe.Pointer(&generation))); errno != 0 {
		if handle := fileHandle(fd); handle != "" {
			return fmt.Sprintf("%d-%s", stat.Ino, handle), nil
		}
		return fmt.Sprint(stat.Ino), nil
	}
	return fmt.Sprintf("%d-%d", stat.Ino, binary.NativeEndian.Uint32(generation[:])), nil
}

// SameVersion compares a recorded version with a folder's. An older nook recorded only the inode; that still
// counts, so updating nook doesn't restart every app.
func SameVersion(recorded, version string) bool {
	inode, _, _ := strings.Cut(version, "-")
	return recorded == version || recorded == inode
}
