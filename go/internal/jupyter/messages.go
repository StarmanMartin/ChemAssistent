package jupyter

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Message is one message of Jupyter's messaging protocol 5.3 as the kernel
// channels websocket carries it (JSON text frames).
type Message struct {
	Header       Header          `json:"header"`
	ParentHeader json.RawMessage `json:"parent_header"`
	Metadata     json.RawMessage `json:"metadata"`
	Content      json.RawMessage `json:"content"`
	Channel      string          `json:"channel"`
	Buffers      []any           `json:"buffers"`
}

// Header is the header of a Message.
type Header struct {
	MsgID    string `json:"msg_id"`
	Username string `json:"username"`
	Session  string `json:"session"`
	MsgType  string `json:"msg_type"`
	Version  string `json:"version"`
	Date     string `json:"date"`
}

// ExecuteOptions are the knobs of Execute.
type ExecuteOptions struct {
	// Timeout stops the run (interrupt) after this long; 0 = no timeout.
	Timeout time.Duration
	// Grace is how long the kernel gets to report idle after an interrupt (default InterruptGrace).
	Grace time.Duration
	// Silent: no execute_input is published and nothing goes into the history (the credentials' way).
	Silent bool
	// NoHistory keeps a non-silent run out of the kernel's history (Python: store_history = not silent).
	NoHistory bool
	// UserExpressions are evaluated after the run, name -> expression.
	UserExpressions map[string]string
}

// UserExpression is the answer to one user expression of the execute_reply.
type UserExpression struct {
	Status string
	// Data is the mime bundle ("text/plain", "application/json", ...).
	Data   map[string]json.RawMessage
	EName  string
	EValue string
}

// Text is the expression's text/plain value ("" if it has none).
func (u UserExpression) Text() string {
	var s string
	if raw, ok := u.Data["text/plain"]; ok && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

// Outcome is what one execution produced (jupyter.py's outcome dict).
type Outcome struct {
	OK     bool
	Stdout string
	// Result is the text/plain of the last execute_result, HasResult tells whether there was one.
	Result    string
	HasResult bool
	Images    []string
	Error     string
	// Outputs are nbformat outputs for the notebook.
	Outputs         []map[string]any
	ExecutionCount  *int
	UserExpressions map[string]UserExpression
	// Interrupted is the reason a stop was forced (timeout or cancel), "" otherwise.
	Interrupted string
	// Unresponsive: the kernel did not report idle within the grace after the interrupt (restart it).
	Unresponsive bool
	// ErrName and ErrValue are the exception class and text of an error.
	ErrName  string
	ErrValue string
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func randomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newRequest builds a shell request and returns it with its msg_id.
func newRequest(session, msgType string, content any) ([]byte, string, error) {
	id := randomID()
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
		"code": code, "silent": o.Silent, "store_history": !o.Silent && !o.NoHistory,
		"user_expressions": ue, "allow_stdin": false, "stop_on_error": true,
	}
}

// parentID is the msg_id of the request a message answers.
func parentID(m *Message) string {
	var p struct {
		MsgID string `json:"msg_id"`
	}
	_ = json.Unmarshal(m.ParentHeader, &p)
	return p.MsgID
}

// Collector turns the messages of one execute_request (matched by the parent msg_id) into an
// Outcome. It does no I/O.
type Collector struct {
	msgID   string
	res     Outcome
	streams []string
	idle    bool
	replied bool
}

// NewCollector collects the answers to the request msgID.
func NewCollector(msgID string) *Collector {
	return &Collector{msgID: msgID, res: Outcome{OK: true, UserExpressions: map[string]UserExpression{}}}
}

// Done is true after status idle AND execute_reply.
func (c *Collector) Done() bool { return c.idle && c.replied }

// Feed handles one raw websocket frame; frames of other requests are ignored.
func (c *Collector) Feed(raw []byte) error {
	var m Message
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("bad frame: %w", err)
	}
	if parentID(&m) != c.msgID {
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
			if json.Unmarshal(raw, &e) == nil {
				c.res.UserExpressions[name] = UserExpression{Status: e.Status, Data: e.Data, EName: e.EName, EValue: e.EValue}
			}
		}
		if r.Status != "ok" {
			if c.res.ErrName == "" {
				c.res.ErrName, c.res.ErrValue = r.EName, r.EValue
			}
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
		if d.Data == nil {
			d.Data = map[string]any{}
		}
		if d.Metadata == nil {
			d.Metadata = map[string]any{}
		}
		out := map[string]any{"output_type": kind, "data": d.Data, "metadata": d.Metadata}
		text, hasText := d.Data["text/plain"].(string)
		png, _ := d.Data["image/png"].(string)
		if kind == "execute_result" {
			out["execution_count"] = d.Count
			c.res.Result, c.res.HasResult = text, hasText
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
			tb = fmt.Sprintf("%s: %s", e.EName, e.EValue)
		}
		c.res.Error = tb
		c.res.ErrName, c.res.ErrValue = e.EName, e.EValue
		if e.Traceback == nil {
			e.Traceback = []string{}
		}
		c.res.Outputs = append(c.res.Outputs, map[string]any{"output_type": "error", "ename": e.EName,
			"evalue": e.EValue, "traceback": e.Traceback})
	case "clear_output":
		c.res.Outputs = nil
		c.streams = nil
	}
	return nil
}

// Finish returns the collected outcome; interrupted is the reason a stop was forced ("" = none).
func (c *Collector) Finish(interrupted string) *Outcome {
	c.res.Stdout = strings.Join(c.streams, "")
	if c.res.Outputs == nil {
		c.res.Outputs = []map[string]any{}
	}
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
