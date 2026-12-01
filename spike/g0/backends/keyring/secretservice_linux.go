//go:build linux

package keyring

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	busName      = "org.freedesktop.secrets"
	servicePath  = "/org/freedesktop/secrets"
	serviceIface = "org.freedesktop.Secret.Service"
	collIface    = "org.freedesktop.Secret.Collection"
	itemIface    = "org.freedesktop.Secret.Item"
	promptIface  = "org.freedesktop.Secret.Prompt"
	noPrompt     = dbus.ObjectPath("/")
	contentType  = "text/plain; charset=utf8" // what libsecret stores
)

// secret is the D-Bus struct (oayays).
type secret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

// SecretService is the freedesktop Secret Service over D-Bus (one "plain"
// session: the secret travels unencrypted over the session bus, which is a
// per-user socket; libsecret negotiates DH+AES where it can, see the report).
type SecretService struct {
	conn    *dbus.Conn
	session dbus.ObjectPath
	// DefaultPath is the object path of the default keyring + "/": write() stores
	// there and ReadAll prefers its items over copies in another keyring.
	DefaultPath string
	defaultColl dbus.ObjectPath
}

// Open connects to the session bus, opens a session and finds the default
// keyring. It fails (like keystore.py) when the Secret Service has none: a bare
// gnome-keyring-daemon answers lookups with nothing and fails stores after ~15 s.
func Open() (*SecretService, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ProbeTimeout)
	defer cancel()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, errorf("no session bus: " + err.Error())
	}
	s := &SecretService{conn: conn}
	svc := conn.Object(busName, servicePath)
	var out dbus.Variant
	if err := svc.CallWithContext(ctx, serviceIface+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&out, &s.session); err != nil {
		conn.Close()
		return nil, errorf("the Secret Service did not open a session: " + describe(ctx, err, ProbeTimeout))
	}
	var coll dbus.ObjectPath
	if err := svc.CallWithContext(ctx, serviceIface+".ReadAlias", 0, "default").Store(&coll); err != nil {
		conn.Close()
		return nil, errorf("the Secret Service did not name its default keyring: " + describe(ctx, err, ProbeTimeout))
	}
	if coll == "" || coll == noPrompt {
		conn.Close()
		return nil, errorf("the Secret Service has no default keyring")
	}
	s.defaultColl = coll
	s.DefaultPath = string(coll) + "/"
	return s, nil
}

func (s *SecretService) Close() error { return s.conn.Close() }

func describe(ctx context.Context, err error, limit time.Duration) string {
	if ctx.Err() != nil {
		return fmt.Sprintf("the keyring did not answer within %g s", limit.Seconds())
	}
	return err.Error()
}

func (s *SecretService) svc() dbus.BusObject { return s.conn.Object(busName, servicePath) }

func schemaAttrs(extra map[string]string) map[string]string {
	attrs := map[string]string{"xdg:schema": Schema}
	for k, v := range extra {
		attrs[k] = v
	}
	return attrs
}

// prompt runs a prompt object and waits for Completed. It returns dismissed=true
// when the user dismissed it, or when no prompt UI could be shown (no display).
func (s *SecretService) prompt(ctx context.Context, p dbus.ObjectPath) (dismissed bool, err error) {
	if p == noPrompt || p == "" {
		return false, nil
	}
	ch := make(chan *dbus.Signal, 4)
	s.conn.Signal(ch)
	defer s.conn.RemoveSignal(ch)
	match := []dbus.MatchOption{dbus.WithMatchObjectPath(p), dbus.WithMatchInterface(promptIface), dbus.WithMatchMember("Completed")}
	if err := s.conn.AddMatchSignalContext(ctx, match...); err != nil {
		return true, err
	}
	defer s.conn.RemoveMatchSignalContext(context.Background(), match...)
	obj := s.conn.Object(busName, p)
	if err := obj.CallWithContext(ctx, promptIface+".Prompt", 0, "").Err; err != nil {
		// Without a display gcr-prompter cannot open: the same as a dismissed prompt.
		return true, nil
	}
	for {
		select {
		case sig := <-ch:
			if sig.Path != p || sig.Name != promptIface+".Completed" {
				continue
			}
			d, _ := sig.Body[0].(bool)
			return d, nil
		case <-ctx.Done():
			obj.Call(promptIface+".Dismiss", 0)
			return true, errorf(fmt.Sprintf("the keyring did not answer within %g s", Timeout.Seconds()))
		}
	}
}

// unlock tries to unlock objects (an unlock prompt may appear) and returns the unlocked ones.
func (s *SecretService) unlock(ctx context.Context, objs []dbus.ObjectPath) ([]dbus.ObjectPath, error) {
	var unlocked []dbus.ObjectPath
	var prompt dbus.ObjectPath
	if err := s.svc().CallWithContext(ctx, serviceIface+".Unlock", 0, objs).Store(&unlocked, &prompt); err != nil {
		return nil, errorf(describe(ctx, err, Timeout))
	}
	if prompt != noPrompt {
		dismissed, err := s.prompt(ctx, prompt)
		if err != nil {
			return nil, err
		}
		if dismissed {
			return unlocked, nil
		}
		// Completed: the result variant lists the unlocked paths, but asking again is simpler.
		var again []dbus.ObjectPath
		var p2 dbus.ObjectPath
		if err := s.svc().CallWithContext(ctx, serviceIface+".Unlock", 0, objs).Store(&again, &p2); err != nil {
			return nil, errorf(describe(ctx, err, Timeout))
		}
		unlocked = again
	}
	return unlocked, nil
}

func (s *SecretService) search(ctx context.Context, attrs map[string]string) (unlocked, locked []dbus.ObjectPath, err error) {
	if err = s.svc().CallWithContext(ctx, serviceIface+".SearchItems", 0, attrs).Store(&unlocked, &locked); err != nil {
		return nil, nil, errorf(describe(ctx, err, Timeout))
	}
	return
}

func (s *SecretService) itemProp(ctx context.Context, item dbus.ObjectPath, name string, out any) error {
	v, err := s.conn.Object(busName, item).GetProperty(itemIface + "." + name)
	if err != nil {
		return err
	}
	return v.Store(out)
}

func (s *SecretService) getSecrets(ctx context.Context, items []dbus.ObjectPath) (map[dbus.ObjectPath]secret, error) {
	if len(items) == 0 {
		return nil, nil
	}
	var out map[dbus.ObjectPath]secret
	if err := s.svc().CallWithContext(ctx, serviceIface+".GetSecrets", 0, items, s.session).Store(&out); err != nil {
		return nil, errorf(describe(ctx, err, Timeout))
	}
	return out, nil
}

// Read is password_lookup_sync: the secret of one key ("" if none). A locked
// keyring is unlocked (prompt) first, like libsecret does.
func (s *SecretService) Read(key string) (string, error) {
	all, err := s.ReadAll([]string{key})
	if err != nil {
		return "", err
	}
	return all[key], nil
}

// ReadAll is one search for every item of the schema (and at most one unlock
// prompt), across all keyrings. Of several copies of a key the one in the
// default keyring counts, else the newest. A key found only locked gives
// ErrStillLocked (a dismissed unlock prompt must not read as "no secrets").
func (s *SecretService) ReadAll(keys []string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	unlocked, locked, err := s.search(ctx, schemaAttrs(nil))
	if err != nil {
		return nil, err
	}
	if len(locked) > 0 {
		more, err := s.unlock(ctx, locked)
		if err != nil {
			return nil, err
		}
		unlocked = append(unlocked, more...)
	}
	secrets, err := s.getSecrets(ctx, unlocked)
	if err != nil {
		return nil, err
	}
	type rank struct {
		inDefault bool
		modified  uint64
	}
	type entry struct {
		rank  rank
		value string
	}
	found := map[string]entry{}
	got := map[dbus.ObjectPath]bool{}
	for _, item := range unlocked {
		var attrs map[string]string
		if err := s.itemProp(ctx, item, "Attributes", &attrs); err != nil {
			return nil, errorf(err.Error())
		}
		key := attrs["key"]
		if !want[key] {
			continue
		}
		sec, ok := secrets[item]
		if !ok {
			continue
		}
		got[item] = true
		var modified uint64
		_ = s.itemProp(ctx, item, "Modified", &modified)
		r := rank{strings.HasPrefix(string(item), s.DefaultPath), modified}
		if cur, ok := found[key]; !ok || r.inDefault && !cur.rank.inDefault || r.inDefault == cur.rank.inDefault && r.modified > cur.rank.modified {
			found[key] = entry{r, string(sec.Value)}
		}
	}
	// Items that stayed locked: a locked copy in another keyring does not count once the key was read.
	stillLocked := false
	for _, item := range locked {
		if got[item] {
			continue
		}
		var attrs map[string]string
		if err := s.itemProp(ctx, item, "Attributes", &attrs); err != nil {
			continue
		}
		if key := attrs["key"]; want[key] {
			if _, ok := found[key]; !ok {
				stillLocked = true
			}
		}
	}
	if stillLocked {
		return nil, errorf(ErrStillLocked.Error())
	}
	out := make(map[string]string, len(found))
	for k, e := range found {
		out[k] = e.value
	}
	return out, nil
}

// Write stores into the default keyring, replacing an item with the same key
// (password_store_sync with COLLECTION_DEFAULT). A locked keyring is unlocked first.
func (s *SecretService) Write(key, value, label string) error {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	coll := s.conn.Object(busName, s.defaultColl)
	if v, err := coll.GetProperty(collIface + ".Locked"); err == nil {
		if locked, _ := v.Value().(bool); locked {
			if _, err := s.unlock(ctx, []dbus.ObjectPath{s.defaultColl}); err != nil {
				return err
			}
			if v, err := coll.GetProperty(collIface + ".Locked"); err == nil {
				if still, _ := v.Value().(bool); still {
					return errorf("the keyring is still locked")
				}
			}
		}
	}
	props := map[string]dbus.Variant{
		itemIface + ".Label":      dbus.MakeVariant(label),
		itemIface + ".Attributes": dbus.MakeVariant(schemaAttrs(map[string]string{"key": key})),
	}
	sec := secret{Session: s.session, Parameters: []byte{}, Value: []byte(value), ContentType: contentType}
	var item, prompt dbus.ObjectPath
	if err := coll.CallWithContext(ctx, collIface+".CreateItem", 0, props, sec, true).Store(&item, &prompt); err != nil {
		return errorf(fmt.Sprintf("the keyring did not store %s: %s", key, describe(ctx, err, Timeout)))
	}
	if prompt != noPrompt {
		if dismissed, err := s.prompt(ctx, prompt); err != nil {
			return err
		} else if dismissed {
			return errorf("the keyring did not store " + key)
		}
	}
	return nil
}

// Delete removes every item with the key (password_clear_sync), in any keyring.
func (s *SecretService) Delete(key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	unlocked, locked, err := s.search(ctx, schemaAttrs(map[string]string{"key": key}))
	if err != nil {
		return err
	}
	if len(locked) > 0 {
		more, err := s.unlock(ctx, locked)
		if err != nil {
			return err
		}
		unlocked = append(unlocked, more...)
	}
	for _, item := range unlocked {
		var prompt dbus.ObjectPath
		if err := s.conn.Object(busName, item).CallWithContext(ctx, itemIface+".Delete", 0).Store(&prompt); err != nil {
			return errorf(describe(ctx, err, Timeout))
		}
		if _, err := s.prompt(ctx, prompt); err != nil {
			return err
		}
	}
	return nil
}

// Lock locks the default keyring (used by the tests to check the locked behaviour).
func (s *SecretService) Lock() error {
	var locked []dbus.ObjectPath
	var prompt dbus.ObjectPath
	return s.svc().Call(serviceIface+".Lock", 0, []dbus.ObjectPath{s.defaultColl}).Store(&locked, &prompt)
}

// OpenStore returns the platform's keyring.
func OpenStore() (Store, error) {
	s, err := Open()
	if err != nil {
		return nil, err
	}
	return s, nil
}
