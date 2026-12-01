package fakeai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type result struct {
	status    int
	chunks    []map[string]any
	done      bool
	raw       string
	reasoning string
	content   string
	calls     map[int]map[string]string // index -> id, name, arguments, extra
}

// post sends a chat request and merges the stream like the agent has to.
func post(t *testing.T, s *Server, body map[string]any) result {
	t.Helper()
	raw, _ := json.Marshal(body)
	response, err := http.Post(s.URL()+"/chat/completions", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	res := result{status: response.StatusCode, calls: map[int]map[string]string{}}
	all, _ := io.ReadAll(response.Body)
	res.raw = string(all)
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		return res
	}
	scanner := bufio.NewScanner(bytes.NewReader(all))
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			res.done = true
			continue
		}
		var c map[string]any
		if err := json.Unmarshal([]byte(payload), &c); err != nil {
			t.Fatalf("bad chunk %q: %v", payload, err)
		}
		res.chunks = append(res.chunks, c)
		choices, _ := c["choices"].([]any)
		for _, choice := range choices {
			delta, _ := choice.(map[string]any)["delta"].(map[string]any)
			if s, ok := delta["reasoning_content"].(string); ok {
				res.reasoning += s
			}
			if s, ok := delta["content"].(string); ok {
				res.content += s
			}
			calls, _ := delta["tool_calls"].([]any)
			for _, call := range calls {
				call := call.(map[string]any)
				index := int(call["index"].(float64))
				entry := res.calls[index]
				if entry == nil {
					entry = map[string]string{}
					res.calls[index] = entry
				}
				if id, ok := call["id"].(string); ok {
					entry["id"] = id
				}
				if extra, ok := call["extra_content"]; ok {
					raw, _ := json.Marshal(extra)
					entry["extra"] = string(raw)
				}
				fn, _ := call["function"].(map[string]any)
				entry["name"] += asString(fn["name"])
				entry["arguments"] += asString(fn["arguments"])
			}
		}
	}
	return res
}

func asString(v any) string { s, _ := v.(string); return s }

func newServer(t *testing.T, script ...Turn) *Server {
	s := New(script...)
	t.Cleanup(s.Close)
	return s
}

var hello = map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}}

func TestStreamedAnswerInThirds(t *testing.T) {
	s := newServer(t, Turn{Content: "Hello from the lab."})
	res := post(t, s, hello)
	if res.status != 200 || !res.done || res.content != "Hello from the lab." {
		t.Fatalf("%+v", res)
	}
	if len(res.chunks) != 3 {
		t.Fatalf("%d chunks, want 3", len(res.chunks))
	}
	if reqs := s.Requests(); len(reqs) != 1 || reqs[0]["messages"] == nil {
		t.Fatal(reqs)
	}
}

func TestReasoningComesFirst(t *testing.T) {
	s := newServer(t, Turn{Reasoning: "The user says hi.", Content: "Hello."})
	res := post(t, s, hello)
	if res.reasoning != "The user says hi." || res.content != "Hello." {
		t.Fatalf("%+v", res)
	}
	first := res.chunks[0]["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
	if _, ok := first["reasoning_content"]; !ok {
		t.Fatal("reasoning is not first")
	}
}

func TestToolCallsAreSplitAcrossDeltas(t *testing.T) {
	s := newServer(t, Turn{ToolCalls: []Call{
		{Name: "list_files", Arguments: map[string]any{"path": "reference"}},
		{Name: "read_file", Arguments: `{"path": "a.md", "oops`, ID: "id-2", ExtraContent: map[string]any{"google": map[string]any{"thought_signature": "sig"}}},
	}})
	res := post(t, s, hello)
	if len(res.calls) != 2 {
		t.Fatalf("%+v", res.calls)
	}
	if c := res.calls[0]; c["id"] != "call_1" || c["name"] != "list_files" || c["arguments"] != `{"path":"reference"}` {
		t.Fatalf("%+v", c)
	}
	if c := res.calls[1]; c["id"] != "id-2" || c["name"] != "read_file" || c["arguments"] != `{"path": "a.md", "oops` ||
		c["extra"] != `{"google":{"thought_signature":"sig"}}` {
		t.Fatalf("%+v", c)
	}
	// the name really is in two deltas and the arguments in three
	names, args := 0, 0
	for _, c := range res.chunks {
		delta := c["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
		for _, call := range delta["tool_calls"].([]any) {
			if call.(map[string]any)["index"].(float64) != 0 {
				continue
			}
			fn := call.(map[string]any)["function"].(map[string]any)
			if fn["name"] != "" {
				names++
			}
			if fn["arguments"] != "" {
				args++
			}
		}
	}
	if names != 2 || args != 3 {
		t.Fatalf("names in %d deltas, arguments in %d", names, args)
	}
}

func TestPlainAnswer(t *testing.T) {
	s := newServer(t,
		Turn{Content: "One shot.", Plain: true, Usage: map[string]any{"prompt_tokens": 3}},
		Turn{Plain: true, ToolCalls: []Call{{Name: "list_files"}}})
	res := post(t, s, hello)
	var answer map[string]any
	if err := json.Unmarshal([]byte(res.raw), &answer); err != nil {
		t.Fatal(res.raw)
	}
	message := answer["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if message["content"] != "One shot." || answer["usage"].(map[string]any)["prompt_tokens"] != float64(3) {
		t.Fatal(res.raw)
	}
	res = post(t, s, hello)
	json.Unmarshal([]byte(res.raw), &answer)
	message = answer["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	call := message["tool_calls"].([]any)[0].(map[string]any)
	if message["content"] != nil || call["id"] != "call_1" || call["function"].(map[string]any)["arguments"] != "{}" {
		t.Fatal(res.raw)
	}
}

func TestHTTPErrorAndStreamError(t *testing.T) {
	s := newServer(t, Turn{Status: 503, Message: "model is overloaded"}, Turn{Status: 401}, Turn{Error: map[string]any{"message": "context length exceeded"}})
	res := post(t, s, hello)
	if res.status != 503 || !strings.Contains(res.raw, `"message":"model is overloaded"`) {
		t.Fatalf("%d %s", res.status, res.raw)
	}
	res = post(t, s, hello)
	if res.status != 401 || !strings.Contains(res.raw, "scripted failure") {
		t.Fatalf("%d %s", res.status, res.raw)
	}
	res = post(t, s, hello)
	if res.status != 200 || len(res.chunks) != 1 || res.chunks[0]["error"].(map[string]any)["message"] != "context length exceeded" {
		t.Fatalf("%d %s", res.status, res.raw)
	}
}

func TestUsageOnlyWhenTheRequestAsks(t *testing.T) {
	s := newServer(t, Turn{Content: "hi", Usage: map[string]any{"prompt_tokens": 5, "completion_tokens": 2}}, Turn{Content: "again", Usage: map[string]any{"prompt_tokens": 1}})
	res := post(t, s, map[string]any{"stream_options": map[string]any{"include_usage": true}})
	last := res.chunks[len(res.chunks)-1]
	if len(last["choices"].([]any)) != 0 || last["usage"].(map[string]any)["prompt_tokens"] != float64(5) {
		t.Fatalf("%+v", last)
	}
	res = post(t, s, hello)
	for _, c := range res.chunks {
		if _, ok := c["usage"]; ok {
			t.Fatal("usage sent without stream_options")
		}
	}
	if reqs := s.Requests(); reqs[0]["stream_options"].(map[string]any)["include_usage"] != true {
		t.Fatal(reqs[0])
	}
}

func TestEmptyScriptSaysSo(t *testing.T) {
	s := newServer(t)
	if res := post(t, s, hello); res.content != "[fake AI: the script is empty]" {
		t.Fatal(res.content)
	}
}

func TestScriptNextAndRemaining(t *testing.T) {
	s := newServer(t, Turn{Content: "a"})
	s.ScriptNext(Turn{Content: "b"})
	if s.Remaining() != 2 {
		t.Fatal(s.Remaining())
	}
	if post(t, s, hello).content != "a" || post(t, s, hello).content != "b" || s.Remaining() != 0 {
		t.Fatal("order")
	}
}

func TestHeadersAreRecorded(t *testing.T) {
	s := newServer(t, Turn{Content: "x"})
	request, _ := http.NewRequest("POST", s.URL()+"/chat/completions", strings.NewReader("{}"))
	request.Header.Set("Authorization", "Bearer test-token")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if got := s.HeadersSeen()[0].Get("Authorization"); got != "Bearer test-token" {
		t.Fatal(got)
	}
}

func TestModelsEndpoint(t *testing.T) {
	s := newServer(t)
	get := func() map[string]any {
		response, err := http.Get(s.URL() + "/models")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var out map[string]any
		json.NewDecoder(response.Body).Decode(&out)
		return out
	}
	if data := get()["data"].([]any); len(data) != 1 || data[0].(map[string]any)["id"] != "test-model" {
		t.Fatal(data)
	}
	s.Models = []map[string]any{{"id": "a"}, {"id": "b", "info": map[string]any{"meta": map[string]any{"hidden": true}}}}
	if data := get()["data"].([]any); len(data) != 2 {
		t.Fatal(data)
	}
}

func TestOtherEndpointsAre404(t *testing.T) {
	s := newServer(t)
	response, _ := http.Get(s.URL() + "/embeddings")
	response.Body.Close()
	if response.StatusCode != 404 {
		t.Fatal(response.StatusCode)
	}
	response, _ = http.Post(s.URL()+"/embeddings", "application/json", strings.NewReader("{}"))
	response.Body.Close()
	if response.StatusCode != 404 || len(s.Requests()) != 0 {
		t.Fatal(response.StatusCode, s.Requests())
	}
}

func TestDelayHoldsTheStreamUntilReleasedOrCancelled(t *testing.T) {
	gate := make(chan struct{})
	s := newServer(t, Turn{Content: "This answer is interrupted.", Delay: gate}, Turn{Content: "released", Delay: gate})
	ctx, cancel := context.WithCancel(context.Background())
	request, _ := http.NewRequestWithContext(ctx, "POST", s.URL()+"/chat/completions", strings.NewReader("{}"))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if !s.WaitSending(5 * time.Second) {
		t.Fatal("the stream did not start")
	}
	line, _ := bufio.NewReader(response.Body).ReadString('\n')
	if !strings.HasPrefix(line, "data: ") {
		t.Fatalf("first line %q", line)
	}
	cancel() // like Agent.cancel(): the client closes the connection
	response.Body.Close()

	s.ResetSending()
	close(gate) // the second turn runs through at once
	if res := post(t, s, hello); res.content != "released" {
		t.Fatalf("%q", res.content)
	}
}

func TestPiecesKeepRunes(t *testing.T) {
	got := pieces("Müller→Ärger", 3)
	if strings.Join(got, "") != "Müller→Ärger" || len(got) != 3 {
		t.Fatalf("%q", got)
	}
	if got := pieces("", 3); len(got) != 1 || got[0] != "" {
		t.Fatalf("%q", got)
	}
}
