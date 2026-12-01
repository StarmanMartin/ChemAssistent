package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
)

func modelServer(t *testing.T, payload any) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1"
}

type event struct {
	kind string
	data any
}

func complete(t *testing.T, server *fakeai.Server, req Request) (*Result, error, []event) {
	t.Helper()
	client := &Client{URL: server.URL(), Token: "tok"}
	return run(t, client, context.Background(), req)
}

func run(t *testing.T, client *Client, ctx context.Context, req Request) (*Result, error, []event) {
	t.Helper()
	var events []event
	if req.Model == "" {
		req.Model = "test-model"
	}
	res, err := client.Complete(ctx, req, func(kind string, data any) { events = append(events, event{kind, data}) })
	return res, err, events
}

func TestStreamedText(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Content: "Hello there, world", Reasoning: "hmm let me think",
		Usage: map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
	defer server.Close()
	res, err, events := complete(t, server, Request{Messages: []Message{{"role": "user", "content": "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Message["content"] != "Hello there, world" || res.Message["reasoning_content"] != "hmm let me think" {
		t.Fatalf("%v", res.Message)
	}
	var text string
	thinking := 0
	for _, e := range events {
		switch e.kind {
		case "text":
			text += e.data.(string)
		case "thinking":
			thinking++
		}
	}
	if text != "Hello there, world" || thinking != 1 || events[0].kind != "thinking" {
		t.Fatalf("events %v", events)
	}
	if !res.Keep() || res.Entry["input_tokens"] != int64(10) || res.Entry["output_tokens"] != int64(4) || res.Entry["model"] != "test-model" {
		t.Fatalf("%v", res.Entry)
	}
	body := server.Requests()[0]
	if body["stream"] != true || body["tool_choice"] != "auto" || body["model"] != "test-model" {
		t.Fatalf("%v", body)
	}
	if opts := body["stream_options"].(map[string]any); opts["include_usage"] != true {
		t.Fatal(opts)
	}
	h := server.HeadersSeen()[0]
	if h.Get("Authorization") != "Bearer tok" || h.Get("Content-Type") != "application/json" ||
		h.Get("Accept") != "application/json, text/event-stream" {
		t.Fatal(h)
	}
}

func TestToolCallsMergedWithExtraContent(t *testing.T) {
	extra := map[string]any{"google": map[string]any{"thought_signature": "sig"}}
	server := fakeai.New(fakeai.Turn{Content: "calling", ToolCalls: []fakeai.Call{
		{Name: "execute_python", Arguments: map[string]any{"purpose": "p", "code": "print(1)"}, ExtraContent: extra},
		{Name: "read_file", Arguments: `{"path": "a.md"}`, ID: "mine"},
		{Name: "nameless", Arguments: map[string]any{}},
	}})
	defer server.Close()
	res, err, _ := complete(t, server, Request{})
	if err != nil {
		t.Fatal(err)
	}
	calls := res.ToolCalls()
	if len(calls) != 3 || calls[0]["id"] != "call_1" || calls[1]["id"] != "mine" {
		t.Fatalf("%v", calls)
	}
	fn := calls[0]["function"].(Message)
	if fn["name"] != "execute_python" {
		t.Fatal(fn)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(fn["arguments"].(string)), &args); err != nil || args["code"] != "print(1)" {
		t.Fatal(fn, err)
	}
	same(t, "extra_content", calls[0]["extra_content"], extra)
	if calls[1]["function"].(Message)["arguments"] != `{"path": "a.md"}` {
		t.Fatal(calls[1])
	}
}

func TestPlainAnswer(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Content: "plain", Plain: true,
		ToolCalls: []fakeai.Call{{Name: "list_files", Arguments: map[string]any{}}},
		Usage:     map[string]any{"prompt_tokens": 3, "completion_tokens": 1, "cost": 0.5}})
	defer server.Close()
	res, err, events := complete(t, server, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Message["content"] != "plain" || len(res.ToolCalls()) != 1 || res.Entry["cost"] != 0.5 {
		t.Fatalf("%v %v", res.Message, res.Entry)
	}
	if len(events) != 1 || events[0].data != "plain" {
		t.Fatal(events)
	}
}

func TestEmptyAnswerIsNotKept(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Content: ""})
	defer server.Close()
	res, err, _ := complete(t, server, Request{})
	if err != nil || res.Keep() || res.Message["content"] != nil {
		t.Fatal(res, err)
	}
}

func TestHTTPErrors(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Status: 401, Message: "bad key"}, fakeai.Turn{Status: 500, Message: "boom"})
	defer server.Close()
	_, err, _ := complete(t, server, Request{})
	want := server.URL() + "/chat/completions: HTTP 401 (check the AI token in the settings): bad key"
	if err == nil || err.Error() != want {
		t.Fatalf("%v", err)
	}
	if _, ok := err.(*AgentError); !ok {
		t.Fatal(err)
	}
	_, err, _ = complete(t, server, Request{})
	if err == nil || err.Error() != server.URL()+"/chat/completions: HTTP 500: boom" {
		t.Fatalf("%v", err)
	}
}

func TestErrorDetail(t *testing.T) {
	for in, want := range map[string]string{
		`{"error": {"message": "m"}}`: "m",
		`{"error": "plain"}`:          "plain",
		`{"error": {"code": 1}}`:      `{"error": {"code": 1}}`,
		`{"x": 1}`:                    `{"x": 1}`,
		`[1]`:                         `[1]`,
		`<html>nope</html>`:           `<html>nope</html>`,
		strings.Repeat("ä", 1200):     strings.Repeat("ä", 1000),
	} {
		if got := errorDetail([]byte(in)); got != want {
			t.Errorf("errorDetail(%.30q) = %.40q, want %.40q", in, got, want)
		}
	}
}

func TestErrorInStream(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Error: map[string]any{"message": "overloaded"}})
	defer server.Close()
	_, err, _ := complete(t, server, Request{})
	if err == nil || err.Error() != "overloaded" {
		t.Fatalf("%v", err)
	}
}

func TestUnreachable(t *testing.T) {
	server := fakeai.New()
	url := server.URL()
	server.Close()
	_, err, _ := run(t, &Client{URL: url}, context.Background(), Request{})
	if err == nil || !strings.HasPrefix(err.Error(), "Cannot reach "+url+"/chat/completions: ") {
		t.Fatalf("%v", err)
	}
}

func TestStreamOptionsRefusedForGood(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Status: 400, Message: "Unknown parameter: stream_options"},
		fakeai.Turn{Content: "ok"}, fakeai.Turn{Content: "again"})
	defer server.Close()
	client := &Client{URL: server.URL()}
	res, err, _ := run(t, client, context.Background(), Request{})
	if err != nil || res.Message["content"] != "ok" {
		t.Fatal(res, err)
	}
	if client.StreamUsage() {
		t.Fatal("still asking for usage")
	}
	run(t, client, context.Background(), Request{})
	reqs := server.Requests()
	if len(reqs) != 3 || reqs[0]["stream_options"] == nil || reqs[1]["stream_options"] != nil || reqs[2]["stream_options"] != nil {
		t.Fatal(reqs)
	}
}

func TestOtherErrorsDoNotDropStreamOptions(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Status: 400, Message: "model not found"})
	defer server.Close()
	client := &Client{URL: server.URL()}
	if _, err, _ := run(t, client, context.Background(), Request{}); err == nil || !client.StreamUsage() {
		t.Fatal(err)
	}
	if len(server.Requests()) != 1 {
		t.Fatal("retried")
	}
}

func TestExtraBodyAndTools(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Content: "x"})
	defer server.Close()
	tools := []map[string]any{{"type": "function", "function": map[string]any{"name": "t"}}}
	_, err, _ := complete(t, server, Request{Tools: tools, ExtraBody: map[string]any{"cache": map[string]any{"no-cache": true}, "stream": true}})
	if err != nil {
		t.Fatal(err)
	}
	body := server.Requests()[0]
	if body["cache"].(map[string]any)["no-cache"] != true || len(body["tools"].([]any)) != 1 {
		t.Fatal(body)
	}
}

func TestMessagesSentAsGiven(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Content: "x"})
	defer server.Close()
	msgs := []Message{{"role": "system", "content": "s <&> ü"},
		{"role": "assistant", "content": nil, "reasoning_content": "r",
			"tool_calls": []Message{{"id": "c", "type": "function", "extra_content": map[string]any{"a": 1}, "function": Message{"name": "f", "arguments": "{}"}}}}}
	if _, err, _ := complete(t, server, Request{Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	got := server.Requests()[0]["messages"].([]any)
	if got[0].(map[string]any)["content"] != "s <&> ü" || got[1].(map[string]any)["reasoning_content"] != "r" {
		t.Fatal(got)
	}
}

func TestCancelKeepsPartial(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	server := fakeai.New(fakeai.Turn{Content: "partial text here", Delay: release})
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var res *Result
	var err error
	first := make(chan struct{}, 1)
	go func() {
		defer close(done)
		res, err = (&Client{URL: server.URL()}).Complete(ctx, Request{Model: "m"}, func(kind string, _ any) {
			if kind == "text" {
				select {
				case first <- struct{}{}:
				default:
				}
			}
		})
	}()
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Complete did not return")
	}
	if !IsStopped(err) || err.Error() != "stopped" {
		t.Fatalf("%v", err)
	}
	if res == nil || !strings.HasPrefix("partial text here", res.Message["content"].(string)) {
		t.Fatalf("%v", res)
	}
}

func TestCancelledBeforeRequest(t *testing.T) {
	server := fakeai.New(fakeai.Turn{Content: "x"})
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err, _ := run(t, &Client{URL: server.URL()}, ctx, Request{})
	if res != nil || !IsStopped(err) {
		t.Fatal(res, err)
	}
}

func TestSilenceTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	server := fakeai.New(fakeai.Turn{Content: "slow", Delay: release})
	defer server.Close()
	_, err, _ := run(t, &Client{URL: server.URL(), Timeout: 200 * time.Millisecond}, context.Background(), Request{})
	if err == nil || err.Error() != "The AI connection broke: timed out" {
		t.Fatalf("%v", err)
	}
}

func TestBrokenPlainAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("not json"))
	}))
	defer server.Close()
	_, err, _ := run(t, &Client{URL: server.URL}, context.Background(), Request{})
	if err == nil || !strings.HasPrefix(err.Error(), "The AI connection broke: ") {
		t.Fatalf("%v", err)
	}
}

func TestListModels(t *testing.T) {
	server := fakeai.New()
	defer server.Close()
	server.Models = []map[string]any{{"id": "models/zeta"}, {"id": "alpha"}}
	ids, err := ListModels(context.Background(), server.URL(), "")
	if err != nil || strings.Join(ids, ",") != "alpha,zeta" {
		t.Fatal(ids, err)
	}
	_, err = ListModels(context.Background(), modelServerNotJSON(t), "")
	if err == nil || !strings.HasSuffix(err.Error(), "/models did not return JSON") {
		t.Fatal(err)
	}
}

func modelServerNotJSON(t *testing.T) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) }))
	t.Cleanup(server.Close)
	return server.URL + "/v1"
}

func TestImagesRefusedAndMessage(t *testing.T) {
	msg := ImagesMessage([]PendingImage{{DataURL: "data:x", Path: "/a.pdf", Page: 2, Region: "top"}, {DataURL: "data:y", Path: "/b.png"}})
	parts := msg["content"].([]any)
	if len(parts) != 5 || parts[0].(Message)["text"] != ImagesNote ||
		parts[1].(Message)["text"] != "The image of page 2 of /a.pdf (top):" ||
		parts[3].(Message)["text"] != "The image of /b.png:" {
		t.Fatal(parts)
	}
	if !HasImages([]Message{msg}) {
		t.Fatal("no images")
	}
	err := &AgentError{"x: HTTP 400: gpt is not a multimodal model"}
	if !ImagesRefused(err, []Message{msg}) || ImagesRefused(err, nil) || ImagesRefused(&AgentError{"HTTP 500"}, []Message{msg}) {
		t.Fatal("ImagesRefused")
	}
	if ImagesMessage(nil) != nil {
		t.Fatal("empty")
	}
}

func TestPyDumps(t *testing.T) {
	got := pyDumps(map[string]any{"b": []any{1.0, "ü\U0001F600"}, "a": nil})
	want := strings.ReplaceAll(`{"a": null, "b": [1, "@u00fc@ud83d@ude00"]}`, "@", "\\")
	if got != want {
		t.Fatalf("%q != %q", got, want)
	}
}
