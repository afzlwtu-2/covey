package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"devicebridge/internal/appbackup"
	"devicebridge/internal/bootstrap"
	"devicebridge/protocol"
	"github.com/cespare/xxhash/v2"
	"golang.org/x/sys/unix"
)

// agentUnit is the Linux user service that runs `covey-core agent`.
const agentUnit = bootstrap.AgentUnit

// appBackupCommand backs up and restores the app's own data (identity,
// pairings, settings, vaults, shares, sync and network state). The
// passphrase is the first line of stdin; archive data follows it on
// restore. Without --out/--in the archive streams on stdout/stdin.
func appBackupCommand(state string, args []string) error {
	if len(args) < 2 {
		return errors.New("app-backup create|inspect|restore")
	}
	fs := flag.NewFlagSet("app-backup", flag.ContinueOnError)
	outPath := fs.String("out", "", "write the backup to this file")
	inPath := fs.String("in", "", "read the backup from this file")
	received := fs.Bool("received", false, "include received and deleted files")
	device := fs.String("device", "", "device marker (Android ID); Linux uses /etc/machine-id")
	allowOther := fs.Bool("allow-other-device", false, "restore a backup made on another device")
	stopAgent := fs.Bool("stop-agent", false, "stop and restart the Linux agent service around the restore")
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}
	if *device == "" {
		*device = linuxMachineID()
	}
	stdin := bufio.NewReaderSize(os.Stdin, 64<<10)
	line, err := stdin.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return errors.New("send the passphrase on the first line of stdin")
	}
	passphrase := strings.TrimRight(line, "\r\n")
	switch args[1] {
	case "create":
		var out io.Writer = os.Stdout
		var file *os.File
		if *outPath != "" {
			if file, err = os.OpenFile(*outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err != nil {
				return err
			}
			out = file
		}
		report, err := appbackup.Create(state, out, passphrase, appbackup.Options{
			IncludeReceived: *received, DeviceMarker: *device, Platform: runtime.GOOS,
			AppVersion: appVersionForBackup(), Snapshot: func(path string) error { return snapshotDB(state, path) },
		})
		if file != nil {
			if cerr := errors.Join(file.Sync(), file.Close()); err == nil {
				err = cerr
			}
			if err != nil {
				os.Remove(*outPath)
			} else if err = verifySaved(*outPath, report.XXH64); err != nil {
				os.Remove(*outPath)
			}
		}
		if err != nil {
			return err
		}
		if file != nil {
			return output(report)
		}
		return json.NewEncoder(os.Stderr).Encode(report)
	case "inspect", "restore":
		var in io.Reader = stdin
		if *inPath != "" {
			f, err := os.Open(*inPath)
			if err != nil {
				return err
			}
			defer f.Close()
			in = f
		}
		if args[1] == "inspect" {
			m, err := appbackup.Inspect(in, passphrase)
			if err != nil {
				return backupError(err)
			}
			return output(m)
		}
		restarted := false
		if *stopAgent && runtime.GOOS == "linux" && unitActive() {
			if err := exec.Command("systemctl", "--user", "stop", agentUnit).Run(); err != nil {
				return fmt.Errorf("could not stop the agent service: %w", err)
			}
			restarted = true
		}
		start := func() {
			if restarted {
				_ = exec.Command("systemctl", "--user", "start", agentUnit).Run()
			}
		}
		if busy := stateInUse(state); busy != "" {
			start()
			return fmt.Errorf("agent_running: stop %s before restoring", busy)
		}
		report, err := appbackup.Restore(state, in, passphrase, appbackup.RestoreOptions{
			DeviceMarker: *device, AllowOtherDevice: *allowOther, Rewrite: rewriteDBPaths,
		})
		start()
		if err != nil {
			return backupError(err)
		}
		return output(report)
	}
	return errors.New("app-backup create|inspect|restore")
}

// backupError prefixes stable codes that the app recognises.
func backupError(err error) error {
	switch {
	case errors.Is(err, appbackup.ErrOtherDevice):
		return fmt.Errorf("other_device: %w", err)
	case errors.Is(err, appbackup.ErrWrongPassphrase):
		return fmt.Errorf("wrong_passphrase: %w", err)
	case errors.Is(err, appbackup.ErrNotBackup):
		return fmt.Errorf("not_backup: %w", err)
	}
	return err
}

func appVersionForBackup() string {
	if v := protocol.LocalSoftware().App; v != "" {
		return v
	}
	return protocol.AppVersion
}

func linuxMachineID() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	raw, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func unitActive() bool {
	return exec.Command("systemctl", "--user", "is-active", "--quiet", agentUnit).Run() == nil
}

// stateInUse names a process that still uses the state: the agent recorded
// in agent-status.json, or a holder of the Tailscale sidecar lock.
func stateInUse(state string) string {
	if raw, err := os.ReadFile(filepath.Join(state, "agent-status.json")); err == nil {
		var status struct {
			PID int `json:"pid"`
		}
		if json.Unmarshal(raw, &status) == nil && status.PID > 1 && status.PID != os.Getpid() {
			if cmd, err := os.ReadFile("/proc/" + strconv.Itoa(status.PID) + "/cmdline"); err == nil &&
				strings.Contains(string(cmd), state) {
				return "the agent (pid " + strconv.Itoa(status.PID) + ")"
			}
		}
	}
	for _, name := range []string{"tailnet-agent.lock", "public-share.lock"} {
		f, err := os.OpenFile(filepath.Join(state, name), os.O_RDWR|unix.O_CLOEXEC, 0)
		if err != nil {
			continue
		}
		locked := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil
		if !locked {
			unix.Flock(int(f.Fd()), unix.LOCK_UN)
		}
		f.Close()
		if locked {
			return "the running agent (" + name + ")"
		}
	}
	return ""
}

func openStateDB(path string, readOnly bool) (*sql.DB, error) {
	q := url.Values{"_busy_timeout": {"5000"}}
	if readOnly {
		q.Set("mode", "ro")
	}
	return sql.Open("sqlite3", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
}

// snapshotDB writes a consistent copy of the live database, including
// changes still in its write-ahead log.
func snapshotDB(state, target string) error {
	db, err := openStateDB(filepath.Join(state, "state.db"), true)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("VACUUM INTO ?", target)
	return err
}

// rewriteDBPaths replaces old install paths in text columns of a restored
// database. Binary columns, such as keys, are never touched.
func rewriteDBPaths(path string, pairs [][2]string) (int, error) {
	db, err := openStateDB(path, false)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		return 0, err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return 0, err
		}
		tables = append(tables, name)
	}
	rows.Close()
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	changed := 0
	for _, table := range tables {
		cols, err := db.Query("SELECT name, type FROM pragma_table_info(?)", table)
		if err != nil {
			return changed, err
		}
		var text []string
		for cols.Next() {
			var name, typ string
			if err := cols.Scan(&name, &typ); err != nil {
				cols.Close()
				return changed, err
			}
			if t := strings.ToUpper(typ); t == "" || strings.Contains(t, "TEXT") || strings.Contains(t, "CHAR") || strings.Contains(t, "CLOB") || strings.Contains(t, "JSON") {
				text = append(text, name)
			}
		}
		cols.Close()
		for _, col := range text {
			for _, p := range pairs {
				res, err := db.Exec("UPDATE "+quote(table)+" SET "+quote(col)+" = replace("+quote(col)+", ?, ?) WHERE typeof("+quote(col)+") = 'text' AND instr("+quote(col)+", ?) > 0", p[0], p[1], p[0])
				if err != nil {
					return changed, err
				}
				n, _ := res.RowsAffected()
				changed += int(n)
			}
		}
	}
	return changed, nil
}

// verifySaved re-reads a written backup and checks its XXH64.
func verifySaved(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	got, err := fileXXH64(f)
	if err != nil {
		return err
	}
	if got != want {
		return errors.New("the saved backup failed XXH64 verification")
	}
	return nil
}

func fileXXH64(r io.Reader) (string, error) {
	h := xxhash.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}
