package jobs

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Status is what the Jupyter side knows about a job (its jobs/<id>.json
// outcome, or what the kernel's state says). Zero values mean "absent".
type Status struct {
	// Started and Finished are the server's clock (seconds), 0 = unknown.
	Started  float64 `json:"started"`
	Finished float64 `json:"finished"`
	// State is running, done, failed or lost ("" = unknown).
	State string `json:"state"`
	Error string `json:"error"`
	// Output is the end of what the job printed; OutputChars its full length.
	Output      string `json:"output"`
	OutputChars int    `json:"output_chars"`
	// Result is the repr of the last expression ("" = none).
	Result  string   `json:"result"`
	Figures []string `json:"figures"`
}

// Finish is what finishing a job brought: files copied into the exchange
// folder and notes (files skipped, ...).
type Finish struct {
	Downloaded []string `json:"downloaded"`
	Notes      []string `json:"notes"`
}

// Duration is "5 s", "3 min", "2 h 10 min", "1 d 3 h".
func Duration(seconds float64) string {
	s := int(max(0, seconds))
	switch {
	case s < 60:
		return fmt.Sprintf("%d s", s)
	case s < 3600:
		return fmt.Sprintf("%d min", s/60)
	case s < 86400:
		return fmt.Sprintf("%d h %d min", s/3600, s%3600/60)
	}
	return fmt.Sprintf("%d d %d h", s/86400, s%86400/3600)
}

func nowSeconds() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// lastRunes is s[-n:] (by characters).
func lastRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}

// Report is what the agent learns about a job that ended.
func Report(job Job, status Status, finish Finish) string {
	var took string
	if status.Started != 0 && status.Finished != 0 {
		took = Duration(status.Finished - status.Started) // both from the server's clock
	} else {
		end := nowSeconds()
		if job.Finished != nil && *job.Finished != 0 {
			end = *job.Finished
		}
		took = Duration(end - job.Started)
	}
	purpose := job.Purpose
	if purpose == "" {
		purpose = "no purpose given"
	}
	head := fmt.Sprintf("Background job %s (%s)", job.ID, purpose)
	var parts []string
	switch job.State {
	case "done":
		parts = []string{fmt.Sprintf("%s finished successfully after %s.", head, took)}
	case "cancelled":
		parts = []string{fmt.Sprintf("%s was cancelled by the user after %s.", head, took)}
	case "lost":
		msg := status.Error
		if msg == "" {
			msg = "its kernel is gone"
		}
		parts = []string{fmt.Sprintf("%s stopped after %s without finishing: %s", head, took, msg)}
	default:
		msg := status.Error
		if msg == "" {
			msg = "no error message"
		}
		parts = []string{fmt.Sprintf("%s failed after %s:\n%s", head, took, msg)}
	}
	if strings.TrimFunc(status.Output, pyIsSpace) != "" {
		total := status.OutputChars
		if total == 0 {
			total = utf8.RuneCountInString(status.Output)
		}
		output := lastRunes(status.Output, ReportOutputChars)
		shown := ""
		if n := utf8.RuneCountInString(output); total > n {
			shown = " (the last " + strconv.Itoa(n) + " of " + strconv.Itoa(total) + " characters)"
		}
		parts = append(parts, "Printed output"+shown+":\n"+strings.TrimRightFunc(output, pyIsSpace))
	}
	if job.State == "done" {
		result := status.Result
		if result == "" {
			result = "none"
		}
		parts = append(parts, "Value of the last expression: "+result)
	}
	for _, item := range []struct {
		title string
		names []string
	}{{"Figures it showed, saved in `exchange`", status.Figures}, {"New or changed in `exchange` from JupyterLab", finish.Downloaded}} {
		if len(item.names) > 0 {
			parts = append(parts, item.title+": "+strings.Join(item.names, ", "))
		}
	}
	parts = append(parts, finish.Notes...)
	if job.State != "cancelled" {
		parts = append(parts, "Continue with the task this job was for and tell the user what came out.")
	}
	return strings.Join(parts, "\n\n")
}

// pyIsSpace is Python's str.isspace for one character.
func pyIsSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0x1c, 0x1d, 0x1e, 0x1f, 0x85, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}
