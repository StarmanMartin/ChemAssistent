package jobs

import (
	"bytes"
	"encoding/json"
	"sort"
)

// Job is one entry of the registry (jobs.json). Unknown keys survive a
// read-modify-write (Extra).
type Job struct {
	ID           string
	Conversation string
	Purpose      string
	Server       string
	Folder       string
	Kernel       string
	NotebookURL  string
	Started      float64
	// State is running, cancelling, done, failed, lost or cancelled.
	State    string
	Finished *float64
	Report   string
	// Delivered: the report went to the agent.
	Delivered bool
	// Problem is why the watcher cannot check the job now.
	Problem string
	// Wake: the report starts a turn of the agent (false for a cancelled job).
	Wake bool
	// Notified: the user was told (desktop notification).
	Notified bool
	// Stopped: a watcher round shut the kernel down after a cancel.
	Stopped bool
	// Extra holds the keys this package does not know.
	Extra map[string]json.RawMessage
}

var knownKeys = []string{"id", "conversation", "purpose", "server", "folder", "kernel", "notebook_url", "started",
	"state", "finished", "report", "delivered", "problem", "wake", "notified", "stopped"}

func decodeField[T any](fields map[string]json.RawMessage, key string, into *T) {
	if raw, ok := fields[key]; ok {
		var v T
		if json.Unmarshal(raw, &v) == nil {
			*into = v
		}
	}
}

// UnmarshalJSON reads a registry entry; a field of the wrong type stays empty.
func (j *Job) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*j = Job{Wake: true}
	decodeField(fields, "id", &j.ID)
	decodeField(fields, "conversation", &j.Conversation)
	decodeField(fields, "purpose", &j.Purpose)
	decodeField(fields, "server", &j.Server)
	decodeField(fields, "folder", &j.Folder)
	decodeField(fields, "kernel", &j.Kernel)
	decodeField(fields, "notebook_url", &j.NotebookURL)
	decodeField(fields, "started", &j.Started)
	decodeField(fields, "state", &j.State)
	decodeField(fields, "finished", &j.Finished)
	decodeField(fields, "report", &j.Report)
	decodeField(fields, "delivered", &j.Delivered)
	decodeField(fields, "problem", &j.Problem)
	decodeField(fields, "wake", &j.Wake)
	decodeField(fields, "notified", &j.Notified)
	decodeField(fields, "stopped", &j.Stopped)
	known := map[string]bool{}
	for _, k := range knownKeys {
		known[k] = true
	}
	for k, raw := range fields {
		if !known[k] {
			if j.Extra == nil {
				j.Extra = map[string]json.RawMessage{}
			}
			j.Extra[k] = raw
		}
	}
	return nil
}

// MarshalJSON writes the keys in the order the Python app does; notified and
// stopped only when set.
func (j Job) MarshalJSON() ([]byte, error) {
	type pair struct {
		key string
		val any
	}
	pairs := []pair{{"id", j.ID}, {"conversation", j.Conversation}, {"purpose", j.Purpose}, {"server", j.Server},
		{"folder", j.Folder}, {"kernel", j.Kernel}, {"notebook_url", j.NotebookURL}, {"started", j.Started},
		{"state", j.State}, {"finished", j.Finished}, {"report", j.Report}, {"delivered", j.Delivered},
		{"problem", j.Problem}, {"wake", j.Wake}}
	if j.Notified {
		pairs = append(pairs, pair{"notified", true})
	}
	if j.Stopped {
		pairs = append(pairs, pair{"stopped", true})
	}
	keys := make([]string, 0, len(j.Extra))
	for k := range j.Extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		pairs = append(pairs, pair{k, j.Extra[k]})
	}
	var buf bytes.Buffer
	put := func(v any) error {
		var part bytes.Buffer
		enc := json.NewEncoder(&part)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return err
		}
		buf.Write(bytes.TrimRight(part.Bytes(), "\n"))
		return nil
	}
	buf.WriteByte('{')
	for i, p := range pairs {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := put(p.key); err != nil {
			return nil, err
		}
		buf.WriteByte(':')
		if err := put(p.val); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func (j Job) clone() Job {
	if j.Extra != nil {
		extra := make(map[string]json.RawMessage, len(j.Extra))
		for k, v := range j.Extra {
			extra[k] = v
		}
		j.Extra = extra
	}
	if j.Finished != nil {
		f := *j.Finished
		j.Finished = &f
	}
	return j
}

// Active reports whether the watcher still looks after the job.
func (j Job) Active() bool { return inList(ActiveStates, j.State) }

// IsFinished reports whether the job ended (done, failed, lost, cancelled).
func (j Job) IsFinished() bool { return inList(Finished, j.State) }

func inList(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
