package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Message is one Jupyter messaging protocol 5.3 message as the kernel
// channels websocket carries it (JSON text frames).
type Message struct {
	Header       Header          `json:"header"`
	ParentHeader json.RawMessage `json:"parent_header"`
	Metadata     json.RawMessage `json:"metadata"`
	Content      json.RawMessage `json:"content"`
	Channel      string          `json:"channel"`
	Buffers      []any           `json:"buffers"`
}

type Header struct {
	MsgID    string `json:"msg_id"`
	Username string `json:"username"`
	Session  string `json:"session"`
	MsgType  string `json:"msg_type"`
	Version  string `json:"version"`
	Date     string `json:"date"`
}

// ExecuteOptions are the knobs of an execute_request.
type ExecuteOptions struct {
	Silent          bool
	StoreHistory    bool
	UserExpressions map[string]string
}

// newRequest builds a shell request; it returns the message and its msg_id.
func newRequest(session, msgType string, content any) ([]byte, string, error) {
	id := uuid.NewString()
	raw, err := json.Marshal(content)
	if err != nil {
		return nil, "", err
	}
	msg := Message{
		Header: Header{MsgID: id, Username: "chemassistent", Session: session, MsgType: msgType, Version: "5.3",
			Date: time.Now().UTC().Format(time.RFC3339Nano)},
		ParentHeader: json.RawMessage("{}"), Metadata: json.RawMessage("{}"), Content: raw,
		Channel: "shell", Buffers: []any{},
	}
	out, err := json.Marshal(msg)
	return out, id, err
}

func executeContent(code string, o ExecuteOptions) map[string]any {
	ue := map[string]string{}
	for k, v := range o.UserExpressions {
		ue[k] = v
	}
	return map[string]any{
		"code": code, "silent": o.Silent, "store_history": o.StoreHistory && !o.Silent,
		"user_expressions": ue, "allow_stdin": false, "stop_on_error": true,
	}
}

// Result is what one execution produced (same shape as jupyter.py's outcome).
type Result struct {
	OK             bool
	Stdout         string
	Result         string // text/plain of an execute_result
	Images         []string
	Error          string
	Outputs        []map[string]any // nbformat outputs
	ExecutionCount *int
	// UserExpressions: name -> mime bundle ("application/json", "text/plain") of ok ones.
	UserExpressions map[string]map[string]json.RawMessage
	UserExprErrors  map[string]string
	Interrupted     string // non-empty: stopped by timeout/cancel
	Unresponsive    bool   // did not come back after the interrupt
	ErrName         string // ename of an error reply
	ErrValue        string
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// Collector turns the messages of one execute_request (matched by parent
// msg_id) into a Result. It does no I/O, so it is unit-tested.
type Collector struct {
	msgID   string
	res     Result
	streams []string
	idle    bool
	replied bool
}

func NewCollector(msgID string) *Collector {
	return &Collector{msgID: msgID, res: Result{OK: true,
		UserExpressions: map[string]map[string]json.RawMessage{}, UserExprErrors: map[string]string{}}}
}

// Done is true after status idle AND execute_reply.
func (c *Collector) Done() bool { return c.idle && c.replied }

// Feed handles one raw websocket frame; frames of other requests are ignored.
func (c *Collector) Feed(raw []byte) error {
	var m Message
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("bad frame: %w", err)
	}
	var parent struct {
		MsgID string `json:"msg_id"`
	}
	_ = json.Unmarshal(m.ParentHeader, &parent)
	if parent.MsgID != c.msgID {
		return nil
	}
	kind := m.Header.MsgType
	switch kind {
	case "status":
		var s struct {
			State string `json:"execution_state"`
		}
		_ = json.Unmarshal(m.Content, &s)
		if s.State == "idle" {
			c.idle = true
		}
	case "execute_reply":
		c.replied = true
		var r struct {
			Status          string                     `json:"status"`
			Count           *int                       `json:"execution_count"`
			EName           string                     `json:"ename"`
			EValue          string                     `json:"evalue"`
			UserExpressions map[string]json.RawMessage `json:"user_expressions"`
		}
		if err := json.Unmarshal(m.Content, &r); err != nil {
			return err
		}
		c.res.ExecutionCount = r.Count
		for name, raw := range r.UserExpressions {
			var e struct {
				Status string                     `json:"status"`
				Data   map[string]json.RawMessage `json:"data"`
				EName  string                     `json:"ename"`
				EValue string                     `json:"evalue"`
			}
			if json.Unmarshal(raw, &e) != nil {
				continue
			}
			if e.Status == "ok" {
				c.res.UserExpressions[name] = e.Data
			} else {
				c.res.UserExprErrors[name] = e.EName + ": " + e.EValue
			}
		}
		if r.Status != "ok" {
			c.res.ErrName, c.res.ErrValue = r.EName, r.EValue
			if c.res.Error == "" {
				c.res.OK = false
				if r.EName == "" {
					r.EName = "Error"
				}
				c.res.Error = r.EName + ": " + r.EValue
			}
		}
	case "stream":
		var s struct {
			Name string `json:"name"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(m.Content, &s)
		if s.Name == "" {
			s.Name = "stdout"
		}
		c.streams = append(c.streams, s.Text)
		c.res.Outputs = append(c.res.Outputs, map[string]any{"output_type": "stream", "name": s.Name, "text": s.Text})
	case "execute_result", "display_data":
		var d struct {
			Data     map[string]any `json:"data"`
			Metadata map[string]any `json:"metadata"`
			Count    *int           `json:"execution_count"`
		}
		_ = json.Unmarshal(m.Content, &d)
		out := map[string]any{"output_type": kind, "data": d.Data, "metadata": d.Metadata}
		text, _ := d.Data["text/plain"].(string)
		png, _ := d.Data["image/png"].(string)
		if kind == "execute_result" {
			out["execution_count"] = d.Count
			c.res.Result = text
		} else if text != "" && png == "" {
			c.streams = append(c.streams, text+"\n")
		}
		if png != "" {
			c.res.Images = append(c.res.Images, strings.ReplaceAll(png, "\n", ""))
		}
		c.res.Outputs = append(c.res.Outputs, out)
	case "error":
		var e struct {
			EName     string   `json:"ename"`
			EValue    string   `json:"evalue"`
			Traceback []string `json:"traceback"`
		}
		_ = json.Unmarshal(m.Content, &e)
		c.res.OK = false
		tb := ansi.ReplaceAllString(strings.Join(e.Traceback, "\n"), "")
		if tb == "" {
			tb = e.EName + ": " + e.EValue
		}
		c.res.Error = tb
		c.res.ErrName, c.res.ErrValue = e.EName, e.EValue
		c.res.Outputs = append(c.res.Outputs, map[string]any{"output_type": "error", "ename": e.EName,
			"evalue": e.EValue, "traceback": e.Traceback})
	case "clear_output":
		c.res.Outputs = nil
		c.streams = nil
	}
	return nil
}

// Finish returns the collected result; `interrupted` is the reason a stop was forced.
func (c *Collector) Finish(interrupted string) *Result {
	c.res.Stdout = strings.Join(c.streams, "")
	if interrupted != "" {
		c.res.Interrupted = interrupted
		c.res.OK = false
		if c.res.Error != "" {
			c.res.Error = interrupted + "\n" + c.res.Error
		} else {
			c.res.Error = interrupted
		}
	}
	return &c.res
}
