package publishing

import (
	"encoding/binary"
	"fmt"
	"syscall"
	"unsafe"
)

// The kernel's struct statx and its flags, which the syscall package doesn't have.
const (
	useDescriptorItself = 0x1000 // AT_EMPTY_PATH
	wantBirthTime       = 0x800  // STATX_BTIME
	statxBytes          = 256
	birthSecondsAt      = 80
	birthNanosecondsAt  = 88
)

// birthTime is when the folder was made, which nothing done to it later changes. It's "" where the filesystem doesn't
// keep it.
func birthTime(fd int) string {
	var answer [statxBytes]byte
	emptyPath := [1]byte{}
	_, _, errno := syscall.Syscall6(statxCall, uintptr(fd), uintptr(unsafe.Pointer(&emptyPath)), useDescriptorItself,
		wantBirthTime, uintptr(unsafe.Pointer(&answer)), 0)
	if errno != 0 || binary.NativeEndian.Uint32(answer[:])&wantBirthTime == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%09d", int64(binary.NativeEndian.Uint64(answer[birthSecondsAt:])), binary.NativeEndian.Uint32(answer[birthNanosecondsAt:]))
}
