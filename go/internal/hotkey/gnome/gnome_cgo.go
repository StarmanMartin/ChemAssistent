//go:build linux && cgo

package gnome

/*
#cgo pkg-config: gio-2.0
#include <gio/gio.h>
#include <stdlib.h>
#include <string.h>

static int have_schemas(void) {
	GSettingsSchemaSource *source = g_settings_schema_source_get_default();
	if (source == NULL) return 0;
	GSettingsSchema *a = g_settings_schema_source_lookup(source, "org.gnome.settings-daemon.plugins.media-keys", TRUE);
	GSettingsSchema *b = g_settings_schema_source_lookup(source, "org.gnome.settings-daemon.plugins.media-keys.custom-keybinding", TRUE);
	int ok = a != NULL && b != NULL;
	if (a) g_settings_schema_unref(a);
	if (b) g_settings_schema_unref(b);
	return ok;
}

static char *join_strv(gchar **v) {
	GString *s = g_string_new("");
	for (int i = 0; v != NULL && v[i] != NULL; i++) {
		if (i) g_string_append_c(s, '\n');
		g_string_append(s, v[i]);
	}
	return g_string_free(s, FALSE);
}

// state: paths, name, command, binding as four strings.
static void ca_read(const char *path, char **paths, char **name, char **command, char **binding) {
	GSettings *mk = g_settings_new("org.gnome.settings-daemon.plugins.media-keys");
	GSettings *b = g_settings_new_with_path("org.gnome.settings-daemon.plugins.media-keys.custom-keybinding", path);
	gchar **v = g_settings_get_strv(mk, "custom-keybindings");
	*paths = join_strv(v);
	g_strfreev(v);
	*name = g_settings_get_string(b, "name");
	*command = g_settings_get_string(b, "command");
	*binding = g_settings_get_string(b, "binding");
	g_object_unref(mk);
	g_object_unref(b);
}

// ca_write: accelerator "" removes. Returns 0 on success.
static int ca_write(const char *path, const char *name, const char *accel, const char *command) {
	GSettings *mk = g_settings_new("org.gnome.settings-daemon.plugins.media-keys");
	GSettings *b = g_settings_new_with_path("org.gnome.settings-daemon.plugins.media-keys.custom-keybinding", path);
	gchar **old = g_settings_get_strv(mk, "custom-keybindings");
	int n = 0, found = 0;
	while (old[n] != NULL) { if (strcmp(old[n], path) == 0) found = 1; n++; }
	int ok = 1;
	if (accel[0] == 0) {
		if (found) {
			const gchar **v = g_new0(const gchar *, n + 1);
			int j = 0;
			for (int i = 0; i < n; i++) if (strcmp(old[i], path) != 0) v[j++] = old[i];
			ok &= g_settings_set_strv(mk, "custom-keybindings", v);
			g_free(v);
		}
		g_settings_reset(b, "name");
		g_settings_reset(b, "command");
		g_settings_reset(b, "binding");
	} else {
		ok &= g_settings_set_string(b, "name", name);
		ok &= g_settings_set_string(b, "command", command);
		ok &= g_settings_set_string(b, "binding", accel);
		if (!found) {
			const gchar **v = g_new0(const gchar *, n + 2);
			for (int i = 0; i < n; i++) v[i] = old[i];
			v[n] = path;
			ok &= g_settings_set_strv(mk, "custom-keybindings", v);
			g_free(v);
		}
	}
	g_strfreev(old);
	g_settings_sync();
	g_object_unref(mk);
	g_object_unref(b);
	return ok ? 0 : 1;
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

func register(accelerator, command string) (string, error) {
	if C.have_schemas() == 0 {
		return NoGNOME, nil
	}
	path, name := C.CString(BindingPath), C.CString(BindingName)
	accel, cmd := C.CString(accelerator), C.CString(command)
	defer C.free(unsafe.Pointer(path))
	defer C.free(unsafe.Pointer(name))
	defer C.free(unsafe.Pointer(accel))
	defer C.free(unsafe.Pointer(cmd))
	if C.ca_write(path, name, accel, cmd) != 0 {
		return "", errors.New("could not write the GNOME keybinding settings")
	}
	return "", nil
}

func read() (State, bool) {
	if C.have_schemas() == 0 {
		return State{}, false
	}
	path := C.CString(BindingPath)
	defer C.free(unsafe.Pointer(path))
	var paths, name, command, binding *C.char
	C.ca_read(path, &paths, &name, &command, &binding)
	defer C.g_free(C.gpointer(paths))
	defer C.g_free(C.gpointer(name))
	defer C.g_free(C.gpointer(command))
	defer C.g_free(C.gpointer(binding))
	return State{Paths: split(C.GoString(paths)), Name: C.GoString(name), Command: C.GoString(command), Binding: C.GoString(binding)}, true
}
