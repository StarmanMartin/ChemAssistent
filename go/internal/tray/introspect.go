package tray

import (
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

func sig(name string, args ...string) introspect.Signal {
	s := introspect.Signal{Name: name}
	for _, a := range args {
		s.Args = append(s.Args, introspect.Arg{Type: a})
	}
	return s
}

// export publishes introspection data for path: the methods of obj (found by
// reflection), the properties and the signals, so hosts and d-feet see them.
func export(conn *dbus.Conn, path dbus.ObjectPath, iface string, obj any, props *prop.Properties, signals ...introspect.Signal) error {
	node := &introspect.Node{Name: string(path), Interfaces: []introspect.Interface{
		introspect.IntrospectData,
		prop.IntrospectData,
		{Name: iface, Methods: introspect.Methods(obj), Properties: props.Introspection(iface), Signals: signals},
	}}
	return conn.Export(introspect.NewIntrospectable(node), path, "org.freedesktop.DBus.Introspectable")
}
