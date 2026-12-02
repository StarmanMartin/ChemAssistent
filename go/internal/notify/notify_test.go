package notify

import (
	"os"
	"os/user"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func privateBus(t *testing.T) func() *dbus.Conn {
	t.Helper()
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if os.Getenv("CHEMASSISTENT_PRIVATE_BUS") != "1" || !strings.Contains(addr, "/tmp/dbus-") {
		t.Skip("not on a private bus (run internal/tray/run-private.sh): refusing to touch the session bus")
	}
	if u, _ := user.Current(); u != nil && strings.Contains(addr, "/run/user/"+u.Uid+"/bus") {
		t.Fatalf("the address %q is the real session bus", addr)
	}
	return func() *dbus.Conn {
		conn, err := dbus.ConnectSessionBus()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
}

type call struct {
	App, Icon, Summary, Body string
	Replaces                 uint32
	Actions                  []string
	Timeout                  int32
}

type fakeServer struct {
	conn *dbus.Conn
	mu   sync.Mutex
	got  []call
	next uint32
}

func (s *fakeServer) Notify(app string, replaces uint32, icon, summary, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.got = append(s.got, call{app, icon, summary, body, replaces, actions, timeout})
	return s.next, nil
}

func (s *fakeServer) CloseNotification(id uint32) *dbus.Error {
	s.conn.Emit(path, iface+".NotificationClosed", id, uint32(3))
	return nil
}

func wait(t *testing.T, ch chan string, want string) {
	t.Helper()
	select {
	case got := <-ch:
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s did not happen", want)
	}
}

func TestNotifyWithActions(t *testing.T) {
	connect := privateBus(t)
	sconn := connect()
	server := &fakeServer{conn: sconn}
	if err := sconn.Export(server, path, iface); err != nil {
		t.Fatal(err)
	}
	if reply, err := sconn.RequestName(service, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal(reply, err)
	}

	n, err := New(connect())
	if err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	events := make(chan string, 8)
	id, err := n.Show(Notification{AppName: "chem-assistent", Icon: "/x/chem-assistent.svg", Summary: "Background job finished", Body: "Optimise the geometry",
		Actions: []Action{
			{Key: "default", Label: "Continue", OnInvoked: func() { events <- "default" }},
			{Key: "continue", Label: "Continue the conversation", OnInvoked: func() { events <- "continue" }},
		},
		OnClosed: func() { events <- "closed" }})
	if err != nil || id != 1 {
		t.Fatal(id, err)
	}
	server.mu.Lock()
	c := server.got[0]
	server.mu.Unlock()
	if c.App != "chem-assistent" || c.Summary != "Background job finished" || c.Body != "Optimise the geometry" || c.Icon != "/x/chem-assistent.svg" ||
		len(c.Actions) != 4 || c.Actions[0] != "default" || c.Actions[3] != "Continue the conversation" || c.Timeout != -1 {
		t.Errorf("call %+v", c)
	}

	sconn.Emit(path, iface+".ActionInvoked", id, "continue")
	wait(t, events, "continue")
	sconn.Emit(path, iface+".ActionInvoked", id, "unknown") // no handler: ignored
	sconn.Emit(path, iface+".ActionInvoked", uint32(77), "default")
	sconn.Emit(path, iface+".NotificationClosed", id, uint32(2))
	wait(t, events, "closed")
	sconn.Emit(path, iface+".ActionInvoked", id, "default") // after closing: ignored
	select {
	case e := <-events:
		t.Errorf("unexpected %q", e)
	case <-time.After(150 * time.Millisecond):
	}

	id2, _ := n.Show(Notification{Summary: "two", OnClosed: func() { events <- "closed2" }})
	if err := n.Close(id2); err != nil {
		t.Fatal(err)
	}
	wait(t, events, "closed2")
}

func TestNoServer(t *testing.T) {
	connect := privateBus(t)
	n, err := New(connect())
	if err != nil {
		t.Fatal(err)
	}
	defer n.Stop()
	if _, err := n.Show(Notification{Summary: "x"}); err == nil {
		t.Error("Show without a notification server succeeded")
	}
}
