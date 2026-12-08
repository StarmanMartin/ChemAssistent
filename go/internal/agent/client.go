// Package agent is the OpenAI-compatible chat client of the app and, later, the
// agent loop: a port of agent.py. This file is one chat completion over HTTP:
// a streamed request with tools, SSE parsing (with a plain JSON answer as the
// fallback), tool-call deltas merged by index, reasoning_content and a call's
// extra_content kept, token usage, cancellation by context.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RequestTimeout is how long a request or the stream may stay silent.
const RequestTimeout = 300 * time.Second

// AgentError is an error whose text the user sees.
type AgentError struct{ Text string }

func (e *AgentError) Error() string { return e.Text }

// ErrStopped ends a completion that ctx cancelled (Python: AgentError("stopped")).
var ErrStopped = &AgentError{"stopped"}

// IsStopped reports whether err is a cancelled completion.
func IsStopped(err error) bool { return errors.Is(err, ErrStopped) }

// Client talks to one OpenAI-compatible endpoint (config's ai_url + ai_token).
// One Client per conversation: it remembers that the server refused
// stream_options and counts call ids.
type Client struct {
	URL   string
	Token string
	// HTTP is the transport (default: a client without an overall timeout).
	HTTP *http.Client
	// Timeout is the silence limit (default RequestTimeout).
	Timeout time.Duration

	noStreamUsage atomic.Bool
	callCounter   atomic.Int64
	once          sync.Once
}

func (c *Client) httpClient() *http.Client {
	// Only inside once: an unsynchronized nil check would race with the write
	// when two goroutines (ModelInfos, Complete) share the client.
	c.once.Do(func() {
		if c.HTTP == nil {
			c.HTTP = &http.Client{}
		}
	})
	return c.HTTP
}

func (c *Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return RequestTimeout
}

// StreamUsage reports whether token counts are still requested
// (stream_options.include_usage); false after a server refused it.
func (c *Client) StreamUsage() bool { return !c.noStreamUsage.Load() }

// reply is an open HTTP answer with its silence watchdog.
type reply struct {
	body     io.ReadCloser
	header   http.Header
	cancel   context.CancelFunc
	timer    *time.Timer
	timeout  time.Duration
	timedOut *atomic.Bool
}

func (r *reply) close() {
	r.timer.Stop()
	r.body.Close()
	r.cancel()
}

// touch restarts the silence timer (a line arrived).
func (r *reply) touch() { r.timer.Reset(r.timeout) }

// readAll reads the whole body, restarting the silence timer with every read
// that brings data (like Python's per-read socket timeout).
func (r *reply) readAll() ([]byte, error) {
	return io.ReadAll(touchReader{r})
}

type touchReader struct{ r *reply }

func (t touchReader) Read(p []byte) (int, error) {
	n, err := t.r.body.Read(p)
	if n > 0 {
		t.r.touch()
	}
	return n, err
}

// describe is the reason text of a read error.
func (r *reply) describe(err error) string {
	if r.timedOut.Load() {
		return "timed out"
	}
	return err.Error()
}

func (c *Client) endpoint(path string) string { return strings.TrimRight(c.URL, "/") + path }

// request is agent.py's _request: GET path, or POST body as JSON. Errors are
// AgentErrors with the texts the user sees.
func (c *Client) request(ctx context.Context, path string, body map[string]any) (*reply, error) {
	url := c.endpoint(path)
	method, payload := http.MethodGet, io.Reader(nil)
	if body != nil {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(body); err != nil {
			return nil, &AgentError{fmt.Sprintf("Cannot reach %s: %v", url, err)}
		}
		method, payload = http.MethodPost, &buf
	}
	reqCtx, cancel := context.WithCancel(ctx)
	timedOut := new(atomic.Bool)
	timeout := c.timeout()
	timer := time.AfterFunc(timeout, func() { timedOut.Store(true); cancel() })
	fail := func(err error) (*reply, error) {
		timer.Stop()
		cancel()
		if ctx.Err() != nil {
			return nil, ErrStopped
		}
		return nil, err
	}
	req, err := http.NewRequestWithContext(reqCtx, method, url, payload)
	if err != nil {
		return fail(&AgentError{fmt.Sprintf("Cannot reach %s: %v", url, err)})
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		reason := err.Error()
		if timedOut.Load() {
			reason = "timed out"
		} else {
			var urlErr interface{ Unwrap() error }
			if errors.As(err, &urlErr) && urlErr.Unwrap() != nil {
				reason = urlErr.Unwrap().Error()
			}
		}
		return fail(&AgentError{fmt.Sprintf("Cannot reach %s: %s", url, reason)})
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4000))
		resp.Body.Close()
		timer.Stop()
		cancel()
		return nil, &AgentError{fmt.Sprintf("%s: HTTP %d%s: %s", url, resp.StatusCode, authHint(resp.StatusCode), errorDetail(raw))}
	}
	timer.Reset(timeout)
	return &reply{body: resp.Body, header: resp.Header, cancel: cancel, timer: timer, timeout: timeout, timedOut: timedOut}, nil
}

func authHint(code int) string {
	if code == 401 || code == 403 {
		return " (check the AI token in the settings)"
	}
	return ""
}

// errorDetail is the error text of a failed answer: the JSON error's message,
// else the first 1000 characters of the body.
func errorDetail(raw []byte) string {
	detail := string([]rune(strings.ToValidUTF8(string(raw), "�"))[:min(1000, len([]rune(strings.ToValidUTF8(string(raw), "�"))))])
	var data any
	if err := json.Unmarshal([]byte(detail), &data); err != nil {
		return detail
	}
	obj, ok := data.(map[string]any)
	if !ok {
		return detail
	}
	errValue, present := obj["error"]
	if !present {
		return detail
	}
	if m, ok := errValue.(map[string]any); ok {
		if msg, ok := m["message"]; ok {
			return pyStr(msg)
		}
		return detail
	}
	return pyStr(errValue)
}

// Request is one chat completion to send.
type Request struct {
	Model string
	// Messages are sent as they are: pass RequestMessages(agent messages).
	Messages []Message
	Tools    []map[string]any
	// ExtraBody is merged over the body (evals: {"cache": {"no-cache": true}}).
	ExtraBody map[string]any
}

// Result is what one completion produced.
type Result struct {
	// Message is the assistant message: content (nil without text),
	// tool_calls (id, type, function{name, arguments}, extra_content),
	// reasoning_content. Add it to the history only when Keep() is true.
	Message Message
	// Usage is the server's usage object (nil if it sent none); Entry the
	// usage_entry of this request.
	Usage map[string]any
	Entry UsageEntry
}

// Keep reports whether the message has text or tool calls (Python appends only those).
func (r *Result) Keep() bool {
	return truthy(r.Message["content"]) || truthy(r.Message["tool_calls"])
}

// ToolCalls are the message's tool calls.
func (r *Result) ToolCalls() []Message {
	calls, _ := r.Message["tool_calls"].([]Message)
	return calls
}

// Complete sends one streamed chat completion with tools. onEvent (may be nil)
// gets ("text", delta) for every piece of answer text and ("thinking", nil)
// once when the model starts reasoning. A cancelled ctx ends it with
// ErrStopped; the Result then holds what had arrived (nil if nothing did). A
// server that refuses stream_options is asked again without them, for good.
// Not safe for concurrent use by one conversation (nor needed).
func (c *Client) Complete(ctx context.Context, req Request, onEvent func(kind string, data any)) (*Result, error) {
	if onEvent == nil {
		onEvent = func(string, any) {}
	}
	body := map[string]any{
		"model":       req.Model,
		"messages":    req.Messages,
		"tools":       req.Tools,
		"tool_choice": "auto",
		"stream":      true,
	}
	for k, v := range req.ExtraBody {
		body[k] = v
	}
	if c.StreamUsage() {
		// The token counts arrive in a last chunk without choices.
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	started := time.Now()
	resp, err := c.request(ctx, "/chat/completions", body)
	// An image refusal is the agent's to handle first (Python checks it before
	// stream_options): its text may quote the request, stream_options included.
	if err != nil && !IsStopped(err) && c.StreamUsage() && strings.Contains(err.Error(), "stream_options") &&
		!ImagesRefused(err, req.Messages) {
		c.noStreamUsage.Store(true) // an older server: no token counts
		delete(body, "stream_options")
		resp, err = c.request(ctx, "/chat/completions", body)
	}
	if err != nil {
		return nil, err
	}
	defer resp.close()

	var content, reasoning strings.Builder
	calls := map[int]Message{}
	thinking := false
	var usage map[string]any
	var streamErr error

	handle := func(chunk map[string]any) error {
		if truthy(chunk["error"]) {
			if m, ok := chunk["error"].(map[string]any); ok {
				if msg, ok := m["message"]; ok {
					return &AgentError{pyStr(msg)}
				}
				return &AgentError{pyfmt.Repr(m)}
			}
			return &AgentError{pyStr(chunk["error"])}
		}
		if u, ok := chunk["usage"].(map[string]any); ok {
			usage = u
		}
		choices, _ := chunk["choices"].([]any)
		for _, c := range choices {
			choice := asMap(c)
			delta := asMap(choice["delta"])
			if text, ok := delta["content"].(string); ok && text != "" {
				content.WriteString(text)
				onEvent("text", text)
			}
			thought, _ := delta["reasoning_content"].(string)
			if !truthy(delta["reasoning_content"]) {
				thought, _ = delta["reasoning"].(string)
			}
			if thought != "" {
				reasoning.WriteString(thought)
				if !thinking {
					thinking = true
					onEvent("thinking", nil)
				}
			}
			deltas, _ := delta["tool_calls"].([]any)
			for _, d := range deltas {
				MergeCall(calls, asMap(d))
			}
		}
		return nil
	}

	if !strings.Contains(resp.header.Get("Content-Type"), "text/event-stream") {
		// A server that ignores "stream": one JSON answer.
		raw, err := resp.readAll()
		if err != nil {
			streamErr = c.readError(ctx, resp, err)
		} else if chunk, err := decodeObject(raw); err != nil {
			streamErr = &AgentError{"The AI connection broke: " + err.Error()}
		} else {
			choices, _ := chunk["choices"].([]any)
			plain := make([]any, 0, len(choices))
			for _, c := range choices {
				choice := asMap(c)
				copied := Message{}
				for k, v := range choice {
					copied[k] = v
				}
				copied["delta"] = asMap(choice["message"])
				plain = append(plain, copied)
			}
			chunk["choices"] = plain
			streamErr = handle(chunk)
		}
	} else {
		reader := bufio.NewReader(resp.body)
		for streamErr == nil {
			line, err := reader.ReadBytes('\n')
			if len(line) > 0 {
				resp.touch()
				text := strings.TrimSpace(strings.ToValidUTF8(string(line), "�"))
				if strings.HasPrefix(text, "data:") {
					payload := strings.TrimSpace(text[5:])
					if payload == "[DONE]" {
						break
					}
					if chunk, jerr := decodeObject([]byte(payload)); jerr == nil {
						streamErr = handle(chunk)
					}
				}
			}
			if err != nil {
				if err != io.EOF {
					streamErr = c.readError(ctx, resp, err)
				}
				break
			}
			if ctx.Err() != nil {
				break
			}
		}
	}
	resp.close()

	var message Message
	{
		message = Message{"role": "assistant", "content": nil}
		if content.Len() > 0 {
			message["content"] = content.String()
		}
		var toolCalls []Message
		indexes := make([]int, 0, len(calls))
		for i := range calls {
			indexes = append(indexes, i)
		}
		sort.Ints(indexes)
		for _, i := range indexes {
			call := calls[i]
			if call["function"].(Message)["name"].(string) == "" {
				continue
			}
			if call["id"].(string) == "" {
				call["id"] = fmt.Sprintf("call_%d", c.callCounter.Add(1))
			}
			toolCalls = append(toolCalls, call)
		}
		if toolCalls != nil {
			message["tool_calls"] = toolCalls
		}
		if reasoning.Len() > 0 {
			// Some reasoning models (DeepSeek) want it back with tool calls.
			message["reasoning_content"] = reasoning.String()
		}
	}
	result := &Result{Message: message, Usage: usage}
	result.Entry = NewUsageEntry(req.Model, time.Since(started).Seconds(), usage)
	result.Entry["context"] = ContextBreakdown(req)

	if streamErr != nil && !IsStopped(streamErr) {
		return nil, streamErr
	}
	if ctx.Err() != nil {
		return result, ErrStopped
	}
	return result, nil
}

// readError turns a failed read into the user's error.
func (c *Client) readError(ctx context.Context, r *reply, err error) error {
	if ctx.Err() != nil {
		return ErrStopped
	}
	return &AgentError{"The AI connection broke: " + r.describe(err)}
}

func decodeObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("extra data")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("the answer is not a JSON object")
	}
	return m, nil
}

// pyDict renders an error object without a message like Python's str(dict).

// MergeCall merges one streamed tool-call delta into calls (by index), as
// Agent._merge_call: some servers send whole calls without an index; the
// arguments of a call are concatenated; extra_content (Gemini's thought
// signature) is kept, since Gemini 3 refuses the next request without it.
func MergeCall(calls map[int]Message, delta Message) {
	index, hasIndex := toInt(delta["index"])
	if !hasIndex {
		known := -1
		if truthy(delta["id"]) {
			keys := make([]int, 0, len(calls))
			for i := range calls {
				keys = append(keys, i)
			}
			sort.Ints(keys)
			for _, i := range keys {
				if calls[i]["id"] == delta["id"] {
					known = i
					break
				}
			}
		}
		switch {
		case known >= 0:
			index = known
		case truthy(delta["id"]) || len(calls) == 0:
			index = len(calls)
		default:
			index = -1
			for i := range calls {
				index = max(index, i)
			}
		}
	}
	call, ok := calls[index]
	if !ok {
		call = Message{"id": "", "type": "function", "function": Message{"name": "", "arguments": ""}}
		calls[index] = call
	}
	if truthy(delta["id"]) {
		call["id"] = pyStr(delta["id"])
	}
	function := call["function"].(Message)
	deltaFunction := asMap(delta["function"])
	if truthy(deltaFunction["name"]) {
		function["name"] = function["name"].(string) + pyStr(deltaFunction["name"])
	}
	if truthy(deltaFunction["arguments"]) {
		arguments := deltaFunction["arguments"]
		if s, ok := arguments.(string); ok {
			function["arguments"] = function["arguments"].(string) + s
		} else {
			function["arguments"] = function["arguments"].(string) + pyDumps(arguments)
		}
	}
	if truthy(delta["extra_content"]) {
		call["extra_content"] = delta["extra_content"]
	}
}

// pyDumps is Python's json.dumps(value) (", " and ": " separators, ASCII only,
// object keys sorted: Go maps have no order).
func pyDumps(v any) string {
	var b strings.Builder
	var write func(v any)
	write = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			b.WriteByte('{')
			for i, k := range keys {
				if i > 0 {
					b.WriteString(", ")
				}
				write(k)
				b.WriteString(": ")
				write(x[k])
			}
			b.WriteByte('}')
		case []any:
			b.WriteByte('[')
			for i, e := range x {
				if i > 0 {
					b.WriteString(", ")
				}
				write(e)
			}
			b.WriteByte(']')
		case string:
			// Without HTML escaping: json.dumps writes <, > and & as they are.
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			enc.Encode(x)
			raw := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
			for _, r := range string(raw) {
				if r < 0x80 {
					b.WriteRune(r)
				} else if r > 0xffff {
					r -= 0x10000
					fmt.Fprintf(&b, "\\u%04x\\u%04x", 0xd800+(r>>10), 0xdc00+(r&0x3ff))
				} else {
					fmt.Fprintf(&b, "\\u%04x", r)
				}
			}
		default:
			raw, _ := json.Marshal(x)
			b.Write(raw)
		}
	}
	write(v)
	return b.String()
}
