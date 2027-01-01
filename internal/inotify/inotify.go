// Package inotify is the kernel's own signal that a folder changed. A watch stays in place while its reader is
// busy: changes wait in a queue, so none is missed between two reads.
package inotify

import (
	"bytes"
	"encoding/binary"
	"os"
	"syscall"
	"time"
)

const queueBuffer = 64 << 10

// Event is one change. Name is the entry in the watched folder; empty when it's the folder itself.
type Event struct {
	Watch int
	Mask  uint32
	Name  string
}

type Watcher struct {
	file    *os.File
	pending []Event
}

func Open() (*Watcher, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, os.NewSyscallError("inotify_init1", err)
	}
	return &Watcher{file: os.NewFile(uintptr(fd), "inotify")}, nil
}

// AddFolder watches folder, never through a link in its last part.
func (w *Watcher) AddFolder(folder string, mask uint32) (int, error) {
	watch := -1
	raw, err := w.file.SyscallConn()
	if err != nil {
		return watch, err
	}
	var addErr error
	if err := raw.Control(func(fd uintptr) {
		watch, addErr = syscall.InotifyAddWatch(int(fd), folder, mask|syscall.IN_ONLYDIR|syscall.IN_DONT_FOLLOW)
	}); err != nil {
		return -1, err
	}
	return watch, os.NewSyscallError("inotify_add_watch", addErr)
}

func (w *Watcher) Remove(watch int) {
	if raw, err := w.file.SyscallConn(); err == nil {
		raw.Control(func(fd uintptr) { syscall.InotifyRmWatch(int(fd), uint32(watch)) })
	}
}

// SetDeadline makes Next give up at deadline.
func (w *Watcher) SetDeadline(deadline time.Time) error { return w.file.SetReadDeadline(deadline) }

func (w *Watcher) Close() error { return w.file.Close() }

// Next waits for the next change.
func (w *Watcher) Next() (Event, error) {
	for len(w.pending) == 0 {
		buffer := make([]byte, queueBuffer)
		n, err := w.file.Read(buffer)
		if err != nil {
			return Event{}, err
		}
		w.pending = parse(buffer[:n])
	}
	next := w.pending[0]
	w.pending = w.pending[1:]
	return next, nil
}

// parse reads struct inotify_event: watch, mask, cookie and name length, four bytes each, then the padded name.
func parse(raw []byte) []Event {
	var events []Event
	for len(raw) >= syscall.SizeofInotifyEvent {
		end := syscall.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(raw[12:]))
		if end > len(raw) {
			break
		}
		events = append(events, Event{
			Watch: int(int32(binary.NativeEndian.Uint32(raw))),
			Mask:  binary.NativeEndian.Uint32(raw[4:]),
			Name:  string(bytes.TrimRight(raw[syscall.SizeofInotifyEvent:end], "\x00")),
		})
		raw = raw[end:]
	}
	return events
}
