// Shared handoff prompt builder for manual switch, failover, quota return and fallback return: names the previous chat ID for chat_summary and lists the project's detached jobs folder and running or unfinished jobs.
package agentchat

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const maxHandoffJobNames = 10

func handoffAccount(a string) string {
	if a == "" {
		return ""
	}
	return " (account " + a + ")"
}

// handoffPrompt builds the continuation message sent to the replacement chat across manual
// switch, failover, quota return and fallback return.
func (m *Manager) handoffPrompt(lead, tag string, prev Info, reason string) string {
	lead = firstNonEmpty(lead, "continue")
	var b strings.Builder
	b.WriteString(lead)
	b.WriteString("\n\n(")
	b.WriteString(tag)
	b.WriteString(": ")
	b.WriteString(reason)
	b.WriteString(".")
	if prev.ID != "" {
		b.WriteString(" Previous chat ID: ")
		b.WriteString(prev.ID)
		b.WriteString(" (use chat_summary with this ID).")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	jobsDir, jobs := ListDetachedJobs(ctx, m.home(), prev.Cwd)
	var running, unfinished []string
	for _, j := range jobs {
		switch j.State {
		case JobRunning:
			running = append(running, j.Name)
		case JobFailed, JobInterrupted:
			unfinished = append(unfinished, j.Name+" ["+j.State+"]")
		}
	}
	if jobsDir != "" {
		b.WriteString(" Detached jobs folder: ")
		b.WriteString(jobsDir)
		var parts []string
		if len(running) > 0 {
			parts = append(parts, "running: "+formatJobNameList(running))
		}
		if len(unfinished) > 0 {
			parts = append(parts, "unfinished: "+formatJobNameList(unfinished))
		}
		if len(parts) > 0 {
			b.WriteString(" (")
			b.WriteString(strings.Join(parts, "; "))
			b.WriteString(")")
		}
		b.WriteString(".")
	}

	if len(running) > 0 || len(unfinished) > 0 {
		b.WriteString(" Adopt running jobs (never restart them), check unfinished ones, chat_summary, the project's lock, PROGRESS.md or handoff in this folder and continue.)")
	} else {
		b.WriteString(" Check chat_summary, any detached jobs, the project's lock, PROGRESS.md or handoff in this folder and continue.)")
	}
	return b.String()
}

func formatJobNameList(names []string) string {
	if len(names) <= maxHandoffJobNames {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(names[:maxHandoffJobNames], ", "), len(names)-maxHandoffJobNames)
}
