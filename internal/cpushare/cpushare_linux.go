//go:build linux

// Linux and Android: the systemd scopes and units of a chat, and the idle scheduling policy where there is no user manager.

package cpushare

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// slice has no dash: one would make it a child of another slice, and then only that parent's
// share counts against the rest of the device.
const slice = "coveyspare.slice"

const cgroupRoot = "/sys/fs/cgroup"

// CPUWeight values of systemd: 0 is "idle" (systemd 252 and newer), the largest "not set".
const (
	weightIdle  = uint64(0)
	weightUnset = ^uint64(0)
)

var mu sync.Mutex // one change at a time

func supported() bool { return true }

// place is where Covey itself runs below the systemd user manager.
type place struct {
	base string // the user manager's cgroup, /user.slice/…/user@1000.service
	self string // Covey's own cgroup
}

// findPlace is false where no systemd user manager runs Covey.
func findPlace() (place, bool) {
	self := cgroupOf(os.Getpid())
	manager := "/user@" + strconv.Itoa(os.Getuid()) + ".service"
	i := strings.Index(self+"/", manager+"/")
	if i < 0 {
		return place{}, false
	}
	p := place{base: self[:i+len(manager)], self: self}
	if p.self == p.base || unix.Access(cgroupRoot+p.base+"/cgroup.procs", unix.W_OK) != nil {
		return place{}, false
	}
	if _, err := os.Stat(busPath()); err != nil {
		return place{}, false
	}
	return p, true
}

func busPath() string { return "/run/user/" + strconv.Itoa(os.Getuid()) + "/bus" }

// cgroupOf is a process's cgroup (v2), empty when the process is gone or cgroups are v1.
func cgroupOf(pid int) string {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	for _, line := range strings.Split(string(b), "\n") {
		if cg, ok := strings.CutPrefix(line, "0::"); ok {
			return cg
		}
	}
	return ""
}

// ended: the process is gone or only waits for its parent to collect it.
func ended(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] == 'Z' || s[i+2] == 'X'
}

func within(cg, parent string) bool { return cg == parent || strings.HasPrefix(cg, parent+"/") }

// unitOf is the innermost systemd service or scope in a cgroup path, with the unit's own cgroup.
func unitOf(cg string) (unit, path string) {
	for ; cg != "" && cg != "/"; cg = filepath.Dir(cg) {
		if name := filepath.Base(cg); strings.HasSuffix(name, ".service") || strings.HasSuffix(name, ".scope") {
			return name, cg
		}
	}
	return "", ""
}

// transient units are those a program started (systemd-run), not ones from a unit file.
func transient(unit string) bool {
	_, err := os.Stat("/run/user/" + strconv.Itoa(os.Getuid()) + "/systemd/transient/" + unit)
	return err == nil
}

// idle says whether a cgroup already runs on spare CPU only. Older systemd or kernels have no
// idle setting; there the smallest weight stands for it.
func idle(cg string) bool {
	if b, err := os.ReadFile(cgroupRoot + cg + "/cpu.idle"); err == nil && strings.TrimSpace(string(b)) == "1" {
		return true
	}
	b, err := os.ReadFile(cgroupRoot + cg + "/cpu.weight")
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

func chatScope(chat string) string {
	id := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return -1
	}, chat)
	if id == "" {
		return ""
	}
	return "covey-chat-" + id + ".scope"
}

// plan sorts a chat's processes: those that change cgroup, and the units that change their weight.
func (p place) plan(scope string, pids []int, least bool) (move []int, units []string) {
	own := p.base + "/" + slice + "/" + scope
	seen := map[string]bool{}
	for _, pid := range pids {
		cg := cgroupOf(pid)
		switch {
		case cg == "" || !within(cg, p.base) || ended(pid):
		case within(cg, own):
			if !least {
				move = append(move, pid)
			}
		case within(cg, p.self):
			if least {
				move = append(move, pid)
			}
		default:
			unit, path := unitOf(cg)
			if unit == "" || seen[unit] || strings.HasPrefix(unit, "covey-chat-") || !transient(unit) {
				continue
			}
			seen[unit] = true
			if idle(path) != least {
				units = append(units, unit)
			}
		}
	}
	return move, units
}

func apply(chat string, pids []int, least bool) error {
	scope := chatScope(chat)
	if scope == "" {
		return errors.New("the chat has no ID")
	}
	mu.Lock()
	defer mu.Unlock()
	p, ok := findPlace()
	if !ok {
		return setPolicy(pids, least)
	}
	move, units := p.plan(scope, pids, least)
	if len(move) == 0 && len(units) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := dbus.Connect("unix:path="+busPath(), dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer conn.Close()
	sd := conn.Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1")
	var errs []error
	if len(move) > 0 {
		if least {
			errs = append(errs, p.enter(ctx, sd, scope, move))
		} else {
			errs = append(errs, writePIDs(p.self, move))
		}
	}
	for _, unit := range units {
		w := weightUnset
		if least {
			w = weightIdle
		}
		if err := setWeight(ctx, sd, unit, w); err != nil && !gone(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// gone: the unit ended meanwhile.
func gone(err error) bool {
	var e dbus.Error
	return errors.As(err, &e) && e.Name == "org.freedesktop.systemd1.NoSuchUnit"
}

type property struct {
	Name  string
	Value dbus.Variant
}

type auxUnit struct {
	Name       string
	Properties []property
}

const managerAPI = "org.freedesktop.systemd1.Manager."

// setWeight changes a unit's CPU share until the next restart of the device.
func setWeight(ctx context.Context, sd dbus.BusObject, unit string, w uint64) error {
	set := func(w uint64) error {
		return sd.CallWithContext(ctx, managerAPI+"SetUnitProperties", 0, unit, true,
			[]property{{"CPUWeight", dbus.MakeVariant(w)}}).Err
	}
	err := set(w)
	if err != nil && w == weightIdle && !gone(err) {
		err = set(1) // systemd older than 252
	}
	return err
}

// enter moves processes into the chat's scope, which is made when it is not there.
func (p place) enter(ctx context.Context, sd dbus.BusObject, scope string, pids []int) error {
	own := p.base + "/" + slice + "/" + scope
	if !idle(p.base + "/" + slice) {
		if err := setWeight(ctx, sd, slice, weightIdle); err != nil {
			return fmt.Errorf("CPU share: %w", err)
		}
	}
	if _, err := os.Stat(cgroupRoot + own); err == nil {
		return writePIDs(own, pids)
	}
	// systemd refuses the whole scope when one process has ended, so it starts with the first
	// that is alive and the others follow.
	var last error
	for i, pid := range pids {
		if ended(pid) {
			continue
		}
		last = sd.CallWithContext(ctx, managerAPI+"StartTransientUnit", 0, scope, "fail", []property{
			{"Description", dbus.MakeVariant("Covey chat on spare CPU")},
			{"PIDs", dbus.MakeVariant([]uint32{uint32(pid)})},
			{"Slice", dbus.MakeVariant(slice)},
			{"CollectMode", dbus.MakeVariant("inactive-or-failed")},
		}, []auxUnit{}).Err
		if last != nil {
			continue
		}
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if within(cgroupOf(pid), own) || ended(pid) {
				break
			}
		}
		if _, err := os.Stat(cgroupRoot + own); err != nil {
			last = errors.New("CPU share: the chat's group did not start")
			continue
		}
		return writePIDs(own, pids[i+1:])
	}
	return last
}

// writePIDs moves processes into a cgroup; one that ended is not an error.
func writePIDs(cg string, pids []int) error {
	var errs []error
	for _, pid := range pids {
		err := os.WriteFile(cgroupRoot+cg+"/cgroup.procs", []byte(strconv.Itoa(pid)), 0)
		if err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// setPolicy sets the scheduling policy of every thread. Going back can be refused without
// privileges; the processes started next are normal anyway, as they come from Covey.
func setPolicy(pids []int, least bool) error {
	policy := uintptr(unix.SCHED_NORMAL)
	if least {
		policy = unix.SCHED_IDLE
	}
	var errs []error
	for _, pid := range pids {
		tasks, _ := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/task")
		for _, t := range tasks {
			tid, err := strconv.Atoi(t.Name())
			if err != nil {
				continue
			}
			cur, _, e := unix.Syscall(unix.SYS_SCHED_GETSCHEDULER, uintptr(tid), 0, 0)
			if e != 0 || (cur == unix.SCHED_IDLE) == least {
				continue
			}
			var param int32 // struct sched_param
			_, _, e = unix.Syscall(unix.SYS_SCHED_SETSCHEDULER, uintptr(tid), policy, uintptr(unsafe.Pointer(&param)))
			if e != 0 && e != unix.ESRCH && !(e == unix.EPERM && !least) {
				errs = append(errs, e)
			}
		}
	}
	return errors.Join(errs...)
}
