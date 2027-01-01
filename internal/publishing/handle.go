package publishing

import (
	"encoding/binary"
	"encoding/hex"
	"syscall"
	"unsafe"
)

// The kernel's struct file_handle and its flags, which the syscall package doesn't have.
const (
	useDescriptorItself = 0x1000 // AT_EMPTY_PATH
	onlyToTellApart     = 0x200  // AT_HANDLE_FID: the handle won't be opened, so more filesystems can give one
	handleHeaderBytes   = 8      // the handle's length, then its type
	maxHandleBytes      = 128    // MAX_HANDLE_SZ
)

// fileHandle is the filesystem's own name for a file, which a later file with the same inode doesn't get. It's ""
// where the filesystem has none, or on a kernel older than 6.5.
func fileHandle(fd int) string {
	var answer [handleHeaderBytes + maxHandleBytes]byte
	binary.NativeEndian.PutUint32(answer[:], maxHandleBytes)
	emptyPath, mount := [1]byte{}, int32(0)
	_, _, errno := syscall.Syscall6(nameToHandleCall, uintptr(fd), uintptr(unsafe.Pointer(&emptyPath)),
		uintptr(unsafe.Pointer(&answer)), uintptr(unsafe.Pointer(&mount)), useDescriptorItself|onlyToTellApart, 0)
	length := binary.NativeEndian.Uint32(answer[:])
	if errno != 0 || length > maxHandleBytes {
		return ""
	}
	return hex.EncodeToString(answer[handleHeaderBytes:][:length])
}
