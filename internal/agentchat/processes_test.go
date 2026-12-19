// Tests the chat processes API: a process started under a chat's ID is listed with its use, counted in the chat's info, stopped on request, and the agent's own process is refused.
package agentchat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"covey/internal/chatprocs"
)

func TestChatProcessesListAndStop(t *testing.T) {
	if !chatprocs.Supported() {
		t.Skip("no /proc")
	}
	m := NewManager(t.TempDir(), &Launcher{})
	id := "proc" + newID()
	s := newSession(m, Info{ID: id, Provider: "claude", Status: StatusIdle})
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()

	start := func(script string) *exec.Cmd {
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), chatprocs.EnvVar+"="+id)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
		return cmd
	}
	// The "agent": Covey started it, so it is the chat's root and cannot be stopped here.
	agent := start("sleep 60; : agent-marker")
	agent.Args = append(agent.Args, "agent-marker")
	s.setProcRoot(agent)
	job := start("sleep 60 & sleep 60; :")

	time.Sleep(200 * time.Millisecond)

	h := m.Handler()
	call := func(method, path, body string) (int, chatprocs.Usage, string) {
		r := httptest.NewRequest(method, Prefix+"/sessions/"+id+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var u chatprocs.Usage
		_ = json.Unmarshal(w.Body.Bytes(), &u)
		return w.Code, u, w.Body.String()
	}
	code, u, body := call(http.MethodGet, "/processes", "")
	if code != http.StatusOK || u.Agent == nil || u.Agent.PID != agent.Process.Pid {
		t.Fatalf("list: %d %s", code, body)
	}
	var jobStart uint64
	for _, j := range u.Jobs {
		if j.PID == job.Process.Pid && j.Kind == chatprocs.KindShell && j.Procs == 3 && j.RSS > 0 {
			jobStart = j.Start
		}
	}
	if jobStart == 0 || s.Info().Processes != u.Count() || u.Count() < 1 {
		t.Fatalf("job not listed or not counted (%d): %s", s.Info().Processes, body)
	}
	if code, _, body := call(http.MethodPost, "/processes/stop", `{"pid":`+itoa(int64(agent.Process.Pid))+`}`); code != http.StatusConflict || !strings.Contains(body, "part of the agent") {
		t.Fatalf("stopping the agent: %d %s", code, body)
	}
	code, u, body = call(http.MethodPost, "/processes/stop", fmt.Sprintf(`{"pid":%d,"start_ticks":%d}`, job.Process.Pid, jobStart))
	if code != http.StatusOK {
		t.Fatalf("stop: %d %s", code, body)
	}
	for _, j := range u.Jobs {
		if j.PID == job.Process.Pid && j.Kind != chatprocs.KindZombie {
			t.Fatalf("job still listed after stop: %s", body)
		}
	}
	if agent.ProcessState != nil {
		t.Fatal("the agent was stopped")
	}
}
