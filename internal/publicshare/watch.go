package publicshare

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// configWatch wakes an idle server when the share configuration changes.
// It uses inotify on the state directory; where that is unavailable it
// falls back to checking the file once a minute.
type configWatch struct {
	dir  string
	fd   int
	wake [2]int
}

func newConfigWatch(dir string) *configWatch {
	w := &configWatch{dir: dir, fd: -1, wake: [2]int{-1, -1}}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return w
	}
	if _, err := unix.InotifyAddWatch(fd, dir, unix.IN_CLOSE_WRITE|unix.IN_MOVED_TO|unix.IN_CREATE|unix.IN_DELETE); err != nil {
		unix.Close(fd)
		return w
	}
	if err := unix.Pipe2(w.wake[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		unix.Close(fd)
		w.wake = [2]int{-1, -1}
		return w
	}
	w.fd = fd
	return w
}

func (w *configWatch) close() {
	for _, fd := range []int{w.fd, w.wake[0], w.wake[1]} {
		if fd >= 0 {
			unix.Close(fd)
		}
	}
}

func configStamp(dir string) (time.Time, int64) {
	info, err := os.Stat(filepath.Join(dir, ConfigFile))
	if err != nil {
		return time.Time{}, -1
	}
	return info.ModTime(), info.Size()
}

// wait blocks until the configuration file changes and reports false when
// ctx ends first.
func (w *configWatch) wait(ctx context.Context) bool {
	mod, size := configStamp(w.dir)
	if w.fd < 0 {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return false
			case <-ticker.C:
				if m, s := configStamp(w.dir); !m.Equal(mod) || s != size {
					return true
				}
			}
		}
	}
	stop := context.AfterFunc(ctx, func() { unix.Write(w.wake[1], []byte{1}) })
	defer stop()
	buf := make([]byte, 4096)
	for {
		fds := []unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLIN}, {Fd: int32(w.wake[0]), Events: unix.POLLIN}}
		if _, err := unix.Poll(fds, -1); err != nil && err != unix.EINTR {
			return ctx.Err() == nil
		}
		if ctx.Err() != nil {
			return false
		}
		for {
			n, err := unix.Read(w.fd, buf)
			if n <= 0 || err != nil {
				break
			}
		}
		// Only a change to the share list matters; locks and status files
		// in the same directory are ignored.
		if m, s := configStamp(w.dir); !m.Equal(mod) || s != size {
			return true
		}
	}
}
