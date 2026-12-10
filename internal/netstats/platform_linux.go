// Linux and Android specifics: interface addresses without netlink (refused to Android apps) and the boot clock.
package netstats

import (
	"bufio"
	"encoding/hex"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ifreqSize is sizeof(struct ifreq) on 64-bit Linux: a 16-byte name and a 24-byte union.
const ifreqSize = 40

// fallbackLinks maps addresses to interface names where net.Interfaces fails.
func fallbackLinks() map[netip.Addr]string {
	out := map[netip.Addr]string{}
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0); err == nil {
			buf := make([]byte, ifreqSize*64)
			conf := struct {
				len int32
				_   int32
				buf uintptr
			}{len: int32(len(buf)), buf: uintptr(unsafe.Pointer(&buf[0]))}
			_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.SIOCGIFCONF, uintptr(unsafe.Pointer(&conf)))
			runtime.KeepAlive(buf)
			unix.Close(fd)
			for off := 0; e == 0 && off+ifreqSize <= int(conf.len) && off+ifreqSize <= len(buf); off += ifreqSize {
				rec := buf[off : off+ifreqSize]
				name := strings.TrimRight(string(rec[:unix.IFNAMSIZ]), "\x00")
				family := *(*uint16)(unsafe.Pointer(&rec[unix.IFNAMSIZ]))
				if family != unix.AF_INET || name == "" {
					continue
				}
				out[netip.AddrFrom4([4]byte(rec[unix.IFNAMSIZ+4:unix.IFNAMSIZ+8]))] = name
			}
		}
	}
	// Each line: address (32 hex digits), index, prefix length, scope, flags, name.
	if f, err := os.Open("/proc/net/if_inet6"); err == nil {
		s := bufio.NewScanner(f)
		for s.Scan() {
			fields := strings.Fields(s.Text())
			if len(fields) < 6 || len(fields[0]) != 32 {
				continue
			}
			raw, err := hex.DecodeString(fields[0])
			if err != nil {
				continue
			}
			out[netip.AddrFrom16([16]byte(raw))] = fields[5]
		}
		f.Close()
	}
	return out
}

// uptime is CLOCK_BOOTTIME, which Android apps can read where /proc/uptime is refused.
func uptime() (time.Duration, bool) {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) != nil || ts.Sec <= 0 {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
