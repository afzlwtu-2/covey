// Detached jobs (~/.local/state/agent-jobs/<project>/<job>/): finds a project's job folder and classifies each job as running, finished, failed or interrupted for session_start and agent handoffs.
package agentchat

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Detached job states reported in session_start and handoff notes.
const (
	JobRunning     = "running"
	JobFinished    = "finished"
	JobFailed      = "failed"
	JobInterrupted = "interrupted"
)

// projectMarkers make a folder a coding project (matching AGENTS.md › Scope).
var projectMarkers = []string{
	".git", "PROGRESS.md", "agents/INDEX.md",
	"package.json", "pubspec.yaml", "pyproject.toml", "Cargo.toml", "go.mod",
	"build.gradle", "build.gradle.kts",
}

// DetachedJob describes one detached job folder under ~/.local/state/agent-jobs/<project>/.
type DetachedJob struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	State      string `json:"state"`
	Unit       string `json:"unit,omitempty"`
	PID        int    `json:"pid,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	HasResult  bool   `json:"has_result,omitempty"`
	HasNotes   bool   `json:"has_notes,omitempty"`
	HasBrief   bool   `json:"has_brief,omitempty"`
	UpdatedUTC string `json:"updated_utc,omitempty"`
	updated    time.Time
}

// Overridable probes so tests do not depend on host systemd or live processes.
var (
	detachedUnitsFn = activeSystemdUnits
	pidAliveFn      = pidAlive
)

// ProjectRoot finds the coding project around folder: the nearest directory up to (not
// including) home with a project marker. ok is false outside a project.
func ProjectRoot(folder, home string) (string, bool) {
	if folder == "" {
		return "", false
	}
	cleanHome := ""
	if home != "" {
		cleanHome = filepath.Clean(home)
	}
	for d := filepath.Clean(folder); ; d = filepath.Dir(d) {
		if (cleanHome != "" && d == cleanHome) || d == filepath.Dir(d) {
			return filepath.Clean(folder), false
		}
		for _, m := range projectMarkers {
			if _, err := os.Stat(filepath.Join(d, m)); err == nil {
				return d, true
			}
		}
	}
}

// IsEmptyProjectDir reports whether folder is an empty directory eligible to become a new
// coding project (excluding $HOME, /, temp/Quick Chat folders, and standard non-project dirs).
func IsEmptyProjectDir(folder, home string) bool {
	if folder == "" || !filepath.IsAbs(folder) {
		return false
	}
	clean := filepath.Clean(folder)
	st, err := os.Stat(clean)
	if err != nil || !st.IsDir() {
		return false
	}
	if clean == filepath.Dir(clean) {
		return false
	}
	if _, isProj := ProjectRoot(clean, home); isProj {
		return false
	}
	if strings.HasPrefix(filepath.Base(clean), "chat-id-") {
		return false
	}
	cleanHome := ""
	if home != "" {
		cleanHome = filepath.Clean(home)
		if clean == cleanHome {
			return false
		}
		for _, skip := range []string{"Downloads", "Documents", "Desktop", "Pictures", "Videos", "Music", ".config", ".claude", ".afzl-covey", ".local", ".cache", ".gemini"} {
			p := filepath.Join(cleanHome, skip)
			if clean == p || strings.HasPrefix(clean, p+string(filepath.Separator)) {
				return false
			}
		}
	}
	underHome := cleanHome != "" && strings.HasPrefix(clean, cleanHome+string(filepath.Separator))
	if !underHome {
		for _, tmp := range []string{"/tmp", filepath.Clean(os.TempDir())} {
			if tmp != "" && (clean == tmp || strings.HasPrefix(clean, tmp+string(filepath.Separator))) {
				return false
			}
		}
	}
	entries, err := os.ReadDir(clean)
	return err == nil && len(entries) == 0
}

func safeJobSlug(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return ""
	}
	return name
}

func isExistingDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// DetachedJobsDir returns ~/.local/state/agent-jobs/<project> and its <project> slug for folder.
func DetachedJobsDir(home, folder string) (dir, slug string) {
	if home == "" || folder == "" {
		return "", ""
	}
	cleanHome := filepath.Clean(home)
	cleanFolder := filepath.Clean(folder)
	root, _ := ProjectRoot(cleanFolder, cleanHome)
	base := filepath.Join(cleanHome, ".local", "state", "agent-jobs")

	rootSlug := safeJobSlug(filepath.Base(root))
	folderSlug := safeJobSlug(filepath.Base(cleanFolder))
	slug = rootSlug
	if slug == "" {
		slug = folderSlug
	} else if folderSlug != "" && folderSlug != rootSlug &&
		!isExistingDir(filepath.Join(base, rootSlug)) &&
		isExistingDir(filepath.Join(base, folderSlug)) {
		slug = folderSlug
	}
	if slug == "" {
		return "", ""
	}
	return filepath.Join(base, slug), slug
}

// ListDetachedJobs returns the project's detached jobs directory and every job in it with its
// current state (running, finished, failed or interrupted), ordered most actionable first.
func ListDetachedJobs(ctx context.Context, home, folder string) (string, []DetachedJob) {
	dir, slug := DetachedJobsDir(home, folder)
	if dir == "" {
		return "", nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return dir, []DetachedJob{}
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		names = append(names, e.Name())
	}
	if len(names) == 0 {
		return dir, []DetachedJob{}
	}

	activeUnits := detachedUnitsFn(ctx, "agent-"+slug+"-*")
	jobs := make([]DetachedJob, 0, len(names))
	for _, name := range names {
		jobPath := filepath.Join(dir, name)
		job := inspectDetachedJob(slug, name, jobPath, activeUnits)
		jobs = append(jobs, job)
	}
	sort.Slice(jobs, func(i, j int) bool {
		ri, rj := jobStateRank(jobs[i].State), jobStateRank(jobs[j].State)
		if ri != rj {
			return ri < rj
		}
		if !jobs[i].updated.Equal(jobs[j].updated) {
			return jobs[i].updated.After(jobs[j].updated)
		}
		return jobs[i].Name < jobs[j].Name
	})
	return dir, jobs
}

func jobStateRank(state string) int {
	switch state {
	case JobRunning:
		return 0
	case JobInterrupted:
		return 1
	case JobFailed:
		return 2
	default:
		return 3
	}
}

func inspectDetachedJob(slug, name, jobPath string, activeUnits map[string]bool) DetachedJob {
	job := DetachedJob{
		Name: name,
		Path: jobPath,
	}
	prefix := "agent-" + slug + "-" + name
	switch {
	case activeUnits[prefix+".service"]:
		job.Unit = prefix + ".service"
	case activeUnits[prefix+".scope"]:
		job.Unit = prefix + ".scope"
	}

	if st, err := os.Stat(jobPath); err == nil {
		job.updated = st.ModTime()
	}
	if children, err := os.ReadDir(jobPath); err == nil {
		for _, c := range children {
			if info, err := c.Info(); err == nil && info.ModTime().After(job.updated) {
				job.updated = info.ModTime()
			}
			if c.IsDir() {
				continue
			}
			switch c.Name() {
			case "brief.md":
				job.HasBrief = true
			case "notes.md":
				job.HasNotes = true
			case "result.md":
				job.HasResult = true
			}
		}
	}
	if !job.updated.IsZero() {
		job.UpdatedUTC = job.updated.UTC().Format(time.RFC3339)
	}

	var hasExit, exitZero bool
	if raw, err := os.ReadFile(filepath.Join(jobPath, "exit")); err == nil {
		s := strings.TrimSpace(string(raw))
		if s != "" {
			hasExit = true
			if code, err := strconv.Atoi(s); err == nil {
				job.ExitCode = &code
				exitZero = code == 0
			}
		}
	}

	if job.Unit == "" && !hasExit && !job.HasResult {
		if raw, err := os.ReadFile(filepath.Join(jobPath, "pid")); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 1 && pidAliveFn(pid) {
				job.PID = pid
			}
		}
	}

	switch {
	case job.Unit != "" || job.PID > 0:
		job.State = JobRunning
	case job.HasResult:
		job.State = JobFinished
	case hasExit && exitZero:
		job.State = JobFinished
	case hasExit:
		job.State = JobFailed
	default:
		job.State = JobInterrupted
	}
	return job
}

func activeSystemdUnits(ctx context.Context, pattern string) map[string]bool {
	if runtime.GOOS != "linux" {
		return nil
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "systemctl", "--user", "list-units",
		"--full", "--plain", "--no-legend", "--no-pager",
		"--state=active,activating,reloading", pattern).Output()
	if err != nil {
		return nil
	}
	return parseSystemdUnits(out)
}

func parseSystemdUnits(out []byte) map[string]bool {
	active := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		active[fields[0]] = true
	}
	return active
}
