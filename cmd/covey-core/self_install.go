// `covey-core self-install`: puts the slim Covey on this Linux computer for the current user (program, identity, agent service and the covey command); `covey install gui` adds the app.
package main

import (
	"context"
	"covey/internal/agentunit"
	"covey/internal/fileutil"
	"covey/internal/selfexe"
	"covey/internal/storage"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// defaultState is where an installed Covey keeps its data on Linux.
func defaultState() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "covey"), nil
}

// selfInstallCommand: self-install [--name NAME] [--no-start]. Running it again updates the
// program and keeps the data, the add-ons and a changed service file.
func selfInstallCommand(state string, args []string) error {
	if runtime.GOOS != "linux" {
		return errors.New("self-install is for Linux computers")
	}
	fs := flag.NewFlagSet("self-install", flag.ContinueOnError)
	name := fs.String("name", "", "this computer's name in Covey (default: its host name)")
	noStart := fs.Bool("no-start", false, "do not start the agent service")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var err error
	if state == "" {
		state, err = defaultState()
	} else {
		state, err = filepath.Abs(state)
	}
	if err != nil {
		return err
	}
	if *name == "" {
		if *name, err = os.Hostname(); err != nil {
			return err
		}
	}
	s, err := storage.Open(state) // creates the private folder
	if err != nil {
		return err
	}
	s.Close()
	self, err := selfexe.Path()
	if err != nil {
		return err
	}
	bin := filepath.Join(state, "bin", "covey-core")
	if err = installCore(self, bin); err != nil {
		return err
	}
	// The installed program does the rest, so everything it writes names its own path.
	run := func(args ...string) error {
		cmd := exec.Command(bin, append([]string{"--state", state}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w: %s", args[0], err, out)
		}
		return nil
	}
	// A new Covey starts without add-ons; one that was here before keeps its choices.
	for _, args := range [][]string{{"modules", "bootstrap"}, {"init", *name}} {
		if err = run(args...); err != nil {
			return err
		}
	}
	if _, err = writeCLIWrapper(state); err != nil {
		return err
	}
	if !unitInstalled(agentUnit) {
		if err = writeUserUnit(agentUnit, agentunit.File(systemdQuote(bin), systemdQuote(state), "auto", "auto", serverAgentPort, true)); err != nil {
			return err
		}
	}
	result := map[string]any{"state": state, "program": bin, "service": agentUnit}
	if !*noStart {
		if out, err := systemctlUser("daemon-reload"); err != nil {
			return fmt.Errorf("systemctl --user daemon-reload: %w (%s)", err, out)
		}
		if out, err := systemctlUser("enable", agentUnit); err != nil {
			return fmt.Errorf("enable %s: %w (%s)", agentUnit, err, out)
		}
		if out, err := systemctlUser("restart", agentUnit); err != nil {
			return fmt.Errorf("start %s: %w (%s)", agentUnit, err, out)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for !unitActive() && ctx.Err() == nil {
			time.Sleep(100 * time.Millisecond)
		}
		result["running"] = unitActive()
	}
	return output(result)
}

// installCore copies the running program into place; the agent may still run the old one.
func installCore(self, bin string) error {
	if a, err := os.Stat(self); err == nil {
		if b, err := os.Stat(bin); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return err
	}
	return fileutil.WriteAtomic(bin, data, 0o755)
}
