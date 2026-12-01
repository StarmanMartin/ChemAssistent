package jupyter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// fakeJupyter is an in-memory Jupyter server: contents, sessions, kernels and the channels websocket
// with scripted kernels.
type fakeJupyter struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	token      string
	password   string // when set: token auth is off and /login is served
	files      map[string]*fakeFile
	sessions   []*fakeSession
	kernels    map[string]*fakeKernel
	clock      int
	nextKern   int
	requests   []string // "METHOD path"
	interrupt  int
	noChannels bool
	// OnRun scripts a kernel: it gets the code and returns what the kernel outputs.
	OnRun func(k *fakeKernel, code string) kernelReply
}

type fakeFile struct {
	dir      bool
	data     []byte
	notebook bool
	mod      string
}

type fakeSession struct{ ID, Path, Kernel string }

type fakeKernel struct {
	ID      string
	State   string // execution_state the REST API reports
	Answers bool   // answers kernel_info_request
	Started bool   // has run the preamble
	Runs    []string
	release chan struct{} // closed by an interrupt
}

type kernelReply struct {
	Stream  string
	Result  string
	PNG     string
	Err     string // ename: evalue of an error
	Hang    bool   // runs until interrupted
	Stuck   bool   // never answers, not even to an interrupt
	Silent  bool
	Display string
}

func newFakeJupyter(t *testing.T, token string) *fakeJupyter {
	f := &fakeJupyter{t: t, token: token, files: map[string]*fakeFile{}, kernels: map[string]*fakeKernel{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeJupyter) config() config.Config {
	return config.Config{JupyterURL: f.srv.URL + "/lab?token=" + f.token, JupyterFolder: "T", JupyterVerifyTLS: true}
}

func (f *fakeJupyter) put(path string, data string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock++
	f.files[path] = &fakeFile{data: []byte(data), mod: fmt.Sprintf("t%d", f.clock)}
}

func (f *fakeJupyter) get(path string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[path]
	if !ok {
		return "", false
	}
	return string(file.data), true
}

func (f *fakeJupyter) kernel(id string) *fakeKernel {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kernels[id]
}

func (f *fakeJupyter) sessionPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, s := range f.sessions {
		out = append(out, s.Path)
	}
	return out
}

func (f *fakeJupyter) authorized(r *http.Request) bool {
	if f.password != "" {
		c, err := r.Cookie("session")
		return err == nil && c.Value == "ok"
	}
	return r.Header.Get("Authorization") == "token "+f.token
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeJupyter) model(path string, file *fakeFile, content bool, format string) map[string]any {
	name := path[strings.LastIndex(path, "/")+1:]
	m := map[string]any{"name": name, "path": path, "last_modified": file.mod, "size": len(file.data), "content": nil}
	switch {
	case file.dir:
		m["type"] = "directory"
		m["size"] = nil
		if content {
			var items []any
			prefix := path + "/"
			if path == "" {
				prefix = ""
			}
			var names []string
			for p := range f.files {
				if strings.HasPrefix(p, prefix) && p != path && !strings.Contains(p[len(prefix):], "/") {
					names = append(names, p)
				}
			}
			sort.Strings(names)
			for _, p := range names {
				items = append(items, f.model(p, f.files[p], false, ""))
			}
			m["content"] = items
		}
	case file.notebook && format == "":
		m["type"] = "notebook"
		m["format"] = "json"
		if content {
			var nb any
			_ = json.Unmarshal(file.data, &nb)
			m["content"] = nb
		}
	default:
		m["type"] = "file"
		if format == "base64" || (format == "" && !utf8.Valid(file.data)) {
			m["format"] = "base64"
			if content {
				m["content"] = base64.StdEncoding.EncodeToString(file.data)
			}
		} else {
			m["format"] = "text"
			if content {
				m["content"] = string(file.data)
			}
		}
	}
	return m
}

func (f *fakeJupyter) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	path := strings.Trim(r.URL.Path, "/")
	if path == "login" && f.password != "" {
		if r.Method == "GET" {
			http.SetCookie(w, &http.Cookie{Name: "_xsrf", Value: "xs", Path: "/"})
			w.WriteHeader(200)
			return
		}
		_ = r.ParseForm()
		if r.Form.Get("password") == f.password && r.Form.Get("_xsrf") == "xs" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "ok", Path: "/"})
			w.Header().Set("Location", "/lab")
			w.WriteHeader(302)
			return
		}
		w.Header().Set("Location", "/login?next=/lab")
		w.WriteHeader(302)
		return
	}
	if !f.authorized(r) {
		writeJSON(w, 403, map[string]any{"message": "Forbidden"})
		return
	}
	if f.password != "" && r.Method != "GET" && r.Header.Get("X-XSRFToken") != "xs" {
		writeJSON(w, 403, map[string]any{"message": "'_xsrf' argument missing from POST"})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case path == "api/status":
		writeJSON(w, 200, map[string]any{"kernels": len(f.kernels)})
	case path == "api":
		writeJSON(w, 200, map[string]any{"version": "9.9"})
	case path == "api/kernelspecs":
		writeJSON(w, 200, map[string]any{"kernelspecs": map[string]any{"python3": map[string]any{}}})
	case strings.HasPrefix(path, "api/contents/"), path == "api/contents":
		f.contents(w, r, strings.TrimPrefix(strings.TrimPrefix(path, "api/contents"), "/"))
	case path == "api/sessions" && r.Method == "POST":
		var body struct{ Path string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, s := range f.sessions {
			if s.Path == body.Path {
				writeJSON(w, 201, map[string]any{"id": s.ID, "path": s.Path, "kernel": map[string]any{"id": s.Kernel}})
				return
			}
		}
		f.nextKern++
		k := &fakeKernel{ID: fmt.Sprintf("k%d", f.nextKern), State: "idle", Answers: true, release: make(chan struct{})}
		f.kernels[k.ID] = k
		s := &fakeSession{ID: "s" + k.ID, Path: body.Path, Kernel: k.ID}
		f.sessions = append(f.sessions, s)
		writeJSON(w, 201, map[string]any{"id": s.ID, "path": s.Path, "kernel": map[string]any{"id": s.Kernel}})
	case path == "api/sessions":
		var list []any
		for _, s := range f.sessions {
			list = append(list, map[string]any{"id": s.ID, "path": s.Path, "kernel": map[string]any{"id": s.Kernel}})
		}
		writeJSON(w, 200, list)
	case strings.HasPrefix(path, "api/sessions/") && r.Method == "DELETE":
		id := strings.TrimPrefix(path, "api/sessions/")
		for i, s := range f.sessions {
			if s.ID == id {
				delete(f.kernels, s.Kernel)
				f.sessions = append(f.sessions[:i], f.sessions[i+1:]...)
				w.WriteHeader(204)
				return
			}
		}
		writeJSON(w, 404, map[string]any{"message": "no session"})
	case strings.HasPrefix(path, "api/kernels/"):
		parts := strings.Split(strings.TrimPrefix(path, "api/kernels/"), "/")
		k := f.kernels[parts[0]]
		if k == nil {
			writeJSON(w, 404, map[string]any{"message": "no kernel"})
			return
		}
		switch {
		case len(parts) == 2 && parts[1] == "interrupt":
			f.interrupt++
			select {
			case <-k.release:
			default:
				close(k.release)
			}
			w.WriteHeader(204)
		case len(parts) == 2 && parts[1] == "restart":
			k.release = make(chan struct{})
			k.Started = false
			k.State = "idle"
			writeJSON(w, 200, map[string]any{"id": k.ID})
		case len(parts) == 2 && parts[1] == "channels" && f.noChannels:
			writeJSON(w, 500, map[string]any{"message": "no websockets"})
		case len(parts) == 2 && parts[1] == "channels":
			f.mu.Unlock()
			f.channels(w, r, k)
			f.mu.Lock()
		case r.Method == "DELETE":
			delete(f.kernels, k.ID)
			w.WriteHeader(204)
		default:
			writeJSON(w, 200, map[string]any{"id": k.ID, "execution_state": k.State})
		}
	default:
		writeJSON(w, 404, map[string]any{"message": "unknown " + path})
	}
}

func (f *fakeJupyter) contents(w http.ResponseWriter, r *http.Request, path string) {
	switch r.Method {
	case "GET":
		file, ok := f.files[path]
		if path == "" {
			file, ok = &fakeFile{dir: true}, true
		}
		if !ok {
			writeJSON(w, 404, map[string]any{"message": "No such file or directory: " + path})
			return
		}
		writeJSON(w, 200, f.model(path, file, r.URL.Query().Get("content") == "1", r.URL.Query().Get("format")))
	case "PUT":
		var body struct {
			Type    string          `json:"type"`
			Format  string          `json:"format"`
			Content json.RawMessage `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.clock++
		file := &fakeFile{mod: fmt.Sprintf("t%d", f.clock)}
		switch body.Type {
		case "directory":
			file.dir = true
		case "notebook":
			file.notebook, file.data = true, body.Content
		default:
			var s string
			_ = json.Unmarshal(body.Content, &s)
			if body.Format == "base64" {
				file.data, _ = base64.StdEncoding.DecodeString(s)
			} else {
				file.data = []byte(s)
			}
		}
		f.files[path] = file
		writeJSON(w, 201, f.model(path, file, false, ""))
	case "DELETE":
		for p := range f.files {
			if p == path || strings.HasPrefix(p, path+"/") {
				delete(f.files, p)
			}
		}
		w.WriteHeader(204)
	}
}

// channels is the kernel websocket: every execute_request is answered as the script says.
func (f *fakeJupyter) channels(w http.ResponseWriter, r *http.Request, k *fakeKernel) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := r.Context()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m Message
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		send := func(kind string, content any) {
			raw, _ := json.Marshal(content)
			out, _ := json.Marshal(Message{Header: Header{MsgID: randomID(), MsgType: kind},
				ParentHeader: mustJSON(map[string]any{"msg_id": m.Header.MsgID}), Content: raw, Channel: "iopub"})
			_ = conn.Write(ctx, websocket.MessageText, out)
		}
		switch m.Header.MsgType {
		case "kernel_info_request":
			f.mu.Lock()
			answers := k.Answers
			f.mu.Unlock()
			if answers {
				send("kernel_info_reply", map[string]any{"status": "ok"})
			}
		case "execute_request":
			var req struct {
				Code            string            `json:"code"`
				Silent          bool              `json:"silent"`
				StoreHistory    bool              `json:"store_history"`
				UserExpressions map[string]string `json:"user_expressions"`
			}
			_ = json.Unmarshal(m.Content, &req)
			f.runCode(ctx, k, req.Code, req.UserExpressions, send)
		}
	}
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func (f *fakeJupyter) runCode(ctx context.Context, k *fakeKernel, code string, ue map[string]string, send func(string, any)) {
	f.mu.Lock()
	k.Runs = append(k.Runs, code)
	select {
	case <-k.release: // an interrupt of an earlier run
		k.release = make(chan struct{})
	default:
	}
	release := k.release
	var reply kernelReply
	fresh := false
	if code == Preamble {
		fresh = !k.Started
		k.Started = true
	} else if f.OnRun != nil {
		f.mu.Unlock()
		reply = f.OnRun(k, code)
		f.mu.Lock()
	}
	f.mu.Unlock()
	send("status", map[string]any{"execution_state": "busy"})
	if reply.Stuck {
		<-ctx.Done()
		return
	}
	userExpr := map[string]any{}
	if code == Preamble {
		for name := range ue {
			text := "False"
			if fresh {
				text = "True"
			}
			userExpr[name] = map[string]any{"status": "ok", "data": map[string]any{"text/plain": text}, "metadata": map[string]any{}}
		}
	}
	status := "ok"
	if reply.Hang {
		select {
		case <-release:
		case <-ctx.Done():
			return
		}
		reply.Err = "KeyboardInterrupt: "
	}
	if reply.Stream != "" {
		send("stream", map[string]any{"name": "stdout", "text": reply.Stream})
	}
	if reply.Display != "" || reply.PNG != "" {
		data := map[string]any{"text/plain": reply.Display}
		if reply.PNG != "" {
			data["image/png"] = reply.PNG
		}
		send("display_data", map[string]any{"data": data, "metadata": map[string]any{}})
	}
	if reply.Result != "" {
		send("execute_result", map[string]any{"data": map[string]any{"text/plain": reply.Result}, "metadata": map[string]any{}, "execution_count": 1})
	}
	if reply.Err != "" {
		status = "error"
		ename, evalue, _ := strings.Cut(reply.Err, ": ")
		send("error", map[string]any{"ename": ename, "evalue": evalue, "traceback": []string{"\x1b[31mTraceback\x1b[0m", ename + ": " + evalue}})
	}
	send("status", map[string]any{"execution_state": "idle"})
	send("execute_reply", map[string]any{"status": status, "execution_count": 1, "user_expressions": userExpr})
}

func (f *fakeJupyter) wasRequested(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if strings.HasPrefix(r, prefix) {
			return true
		}
	}
	return false
}

func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var _ = time.Second
