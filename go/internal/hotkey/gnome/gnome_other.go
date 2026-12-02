//go:build !(linux && cgo)

package gnome

func register(accelerator, command string) (string, error) { return NoGNOME, nil }
func read() (State, bool)                                  { return State{}, false }
