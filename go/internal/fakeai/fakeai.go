// Package fakeai is a scripted stand-in for the AI endpoint (no network, no
// model): a port of tests/fake_ai.py for Go tests.
//
// The agent only speaks the two standard endpoints, so a small HTTP server is
// enough to drive it through any conversation: New(script...) answers one
// scripted Turn per POST /chat/completions, in order, and remembers every
// request body in Requests() so a test can check what the agent sent.
//
// A Turn is one of
//
//	Turn{Content: "text"}                         a streamed answer
//	Turn{Content: ..., Reasoning: "..."}          with reasoning_content (DeepSeek)
//	Turn{ToolCalls: []Call{{Name, Arguments}}}    Arguments may be a map or a string
//	                                              (e.g. broken JSON); ExtraContent like
//	                                              Gemini's thought signature
//	Turn{Content: ..., Plain: true}               one JSON answer, not SSE
//	Turn{Status: 500, Message: "..."}             an HTTP error
//	Turn{Error: map[string]any{"message": ".."}}  an error inside the stream
//	Turn{..., Usage: map[string]any{...}}         token counts: a last chunk without choices
//	                                              (only if the request asks with
//	                                              stream_options.include_usage), or in the
//	                                              plain answer
//
// Everything is sent in several SSE chunks (content in thirds, tool-call names
// and arguments in pieces), which is what real servers do and what the agent's
// delta merging must survive.
package fakeai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Call is one scripted tool call.
type Call struct {
	Name string
	// Arguments is a map (sent as JSON) or a string (sent as it is).
	Arguments any
	// ID defaults to call_<n>.
	ID string
	// ExtraContent is sent on the first delta (Gemini 3's thought signature).
	ExtraContent any
}

// Turn is one scripted answer.
type Turn struct {
	Content   string
	Reasoning string
	ToolCalls []Call
	// Plain: one JSON answer instead of an event stream.
	Plain bool
	// Status answers with this HTTP status and {"error": {"message": Message}}.
	Status  int
	Message string
	// Error is sent inside the stream as {"error": ...}.
	Error any
	Usage map[string]any
	// Delay holds the stream after its first chunk (and every later one) until
	// the channel is closed or receives (at most 10 s): for cancel tests. Sending()
	// reports that the stream has started.
	Delay <-chan struct{}
}

// pieces is text in count roughly equal pieces (at least one).
func pieces(text string, count int) []string {
	runes := []rune(text)
	if len(runes) == 0 {
		return []string{""}
	}
	size := max(1, (len(runes)+count-1)/count)
	var out []string
	for start := 0; start < len(runes); start += size {
		out = append(out, string(runes[start:min(start+size, len(runes))]))
	}
	return out
}

func chunk(delta map[string]any) map[string]any {
	return map[string]any{"id": "chatcmpl-test", "object": "chat.completion.chunk",
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}}
}

func argumentsText(arguments any) string {
	switch a := arguments.(type) {
	case nil:
		return "{}"
	case string:
		return a
	}
	raw, _ := json.Marshal(arguments)
	return string(raw)
}

func callID(call Call, index int) string {
	if call.ID != "" {
		return call.ID
	}
	return "call_" + itoa(index+1)
}

func itoa(n int) string { raw, _ := json.Marshal(n); return string(raw) }

// TurnChunks are the SSE chunks of one scripted turn.
func TurnChunks(turn Turn) []map[string]any {
	if turn.Error != nil {
		return []map[string]any{{"error": turn.Error}}
	}
	var chunks []map[string]any
	for _, piece := range pieces(turn.Reasoning, 2) {
		if piece != "" {
			chunks = append(chunks, chunk(map[string]any{"reasoning_content": piece}))
		}
	}
	for _, piece := range pieces(turn.Content, 3) {
		if piece != "" {
			chunks = append(chunks, chunk(map[string]any{"content": piece}))
		}
	}
	for index, call := range turn.ToolCalls {
		name := []rune(call.Name)
		start, rest := string(name[:min(3, len(name))]), string(name[min(3, len(name)):])
		// id and the start of the name first, then the arguments in pieces.
		first := map[string]any{"index": index, "id": callID(call, index), "type": "function",
			"function": map[string]any{"name": start, "arguments": ""}}
		if call.ExtraContent != nil {
			first["extra_content"] = call.ExtraContent
		}
		chunks = append(chunks, chunk(map[string]any{"tool_calls": []any{first}}))
		chunks = append(chunks, chunk(map[string]any{"tool_calls": []any{map[string]any{
			"index": index, "function": map[string]any{"name": rest, "arguments": ""}}}}))
		for _, piece := range pieces(argumentsText(call.Arguments), 3) {
			chunks = append(chunks, chunk(map[string]any{"tool_calls": []any{map[string]any{
				"index": index, "function": map[string]any{"name": "", "arguments": piece}}}}))
		}
	}
	return chunks
}

// TurnMessage is one scripted turn as a whole message (the non-streaming answer).
func TurnMessage(turn Turn) map[string]any {
	message := map[string]any{"role": "assistant", "content": nil}
	if turn.Content != "" {
		message["content"] = turn.Content
	}
	var calls []any
	for index, call := range turn.ToolCalls {
		calls = append(calls, map[string]any{"id": callID(call, index), "type": "function",
			"function": map[string]any{"name": call.Name, "arguments": argumentsText(call.Arguments)}})
	}
	if calls != nil {
		message["tool_calls"] = calls
	}
	return message
}

// Server is a scripted OpenAI-compatible endpoint; URL() goes into Config.AIURL.
type Server struct {
	// Models are the entries of GET /models "data" (default: one, "test-model").
	Models []map[string]any

	http *httptest.Server
	mu   sync.Mutex
	// script, requests, headers are guarded by mu.
	script   []Turn
	requests []map[string]any
	headers  []http.Header
	sending  chan struct{}
	sendOnce *sync.Once
}

// New starts a server with the given script.
func New(script ...Turn) *Server {
	s := &Server{script: append([]Turn(nil), script...), Models: []map[string]any{{"id": "test-model"}}}
	s.resetSending()
	s.http = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// URL is the base URL (…/v1) for Config.AIURL.
func (s *Server) URL() string { return s.http.URL + "/v1" }

// Close stops the server (open streams are cut).
func (s *Server) Close() { s.http.CloseClientConnections(); s.http.Close() }

// ScriptNext adds turns, e.g. before a retry.
func (s *Server) ScriptNext(turns ...Turn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.script = append(s.script, turns...)
}

// Requests are the bodies of every POST /chat/completions so far.
func (s *Server) Requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.requests...)
}

// HeadersSeen are the headers of those requests.
func (s *Server) HeadersSeen() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]http.Header(nil), s.headers...)
}

// Remaining is the number of scripted turns not used yet.
func (s *Server) Remaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.script)
}

// WaitSending waits until a turn with Delay is streaming (for cancel tests).
func (s *Server) WaitSending(timeout time.Duration) bool {
	s.mu.Lock()
	ch := s.sending
	s.mu.Unlock()
	select {
	case <-ch:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (s *Server) resetSending() {
	s.sending, s.sendOnce = make(chan struct{}), new(sync.Once)
}

func (s *Server) nextTurn() Turn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.script) == 0 {
		// Not a crash: the agent would loop, so say so in the answer.
		return Turn{Content: "[fake AI: the script is empty]"}
	}
	turn := s.script[0]
	s.script = s.script[1:]
	return turn
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	data, _ := json.Marshal(body)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if !strings.HasSuffix(r.URL.Path, "/models") {
			writeJSON(w, 404, map[string]any{"error": "no such endpoint"})
			return
		}
		models := s.Models
		if models == nil {
			models = []map[string]any{}
		}
		writeJSON(w, 200, map[string]any{"data": models})
	case http.MethodPost:
		s.chat(w, r)
	default:
		writeJSON(w, 405, map[string]any{"error": "no such endpoint"})
	}
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.ContentLength != 0 {
		json.NewDecoder(r.Body).Decode(&body)
	}
	if body == nil {
		body = map[string]any{}
	}
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		writeJSON(w, 404, map[string]any{"error": "no such endpoint"})
		return
	}
	options, _ := body["stream_options"].(map[string]any)
	includeUsage, _ := options["include_usage"].(bool)
	s.mu.Lock()
	s.requests = append(s.requests, body)
	s.headers = append(s.headers, r.Header.Clone())
	s.mu.Unlock()

	turn := s.nextTurn()
	if turn.Status != 0 {
		message := turn.Message
		if message == "" {
			message = "scripted failure"
		}
		writeJSON(w, turn.Status, map[string]any{"error": map[string]any{"message": message}})
		return
	}
	if turn.Plain {
		answer := map[string]any{"id": "chatcmpl-test", "object": "chat.completion",
			"choices": []any{map[string]any{"index": 0, "message": TurnMessage(turn), "finish_reason": "stop"}}}
		if turn.Usage != nil {
			answer["usage"] = turn.Usage
		}
		writeJSON(w, 200, answer)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	send := func(payload string) bool {
		if _, err := w.Write([]byte("data: " + payload + "\n\n")); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	for _, c := range TurnChunks(turn) {
		raw, _ := json.Marshal(c)
		if !send(string(raw)) {
			return
		}
		if turn.Delay != nil {
			s.mu.Lock()
			once, ch := s.sendOnce, s.sending
			s.mu.Unlock()
			once.Do(func() { close(ch) })
			select {
			case <-turn.Delay:
			case <-time.After(10 * time.Second):
			case <-r.Context().Done():
				return
			}
		}
	}
	if turn.Usage != nil && includeUsage {
		raw, _ := json.Marshal(map[string]any{"id": "chatcmpl-test", "object": "chat.completion.chunk",
			"choices": []any{}, "usage": turn.Usage})
		send(string(raw))
	}
	send("[DONE]")
}

// ResetSending makes WaitSending wait for the next delayed stream.
func (s *Server) ResetSending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetSending()
}
