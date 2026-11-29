package app

import "reflect"

// Declaring is an Agent that implements optional interfaces it may not
// have, as a plugin's does: it has one only where Declares says so, given
// the interface's type.
type Declaring interface {
	Declares(capability reflect.Type) bool
}

// as is agent as the optional interface T, where it has it.
func as[T any](agent any) (T, bool) {
	t, ok := agent.(T)
	if d, declaring := agent.(Declaring); ok && declaring && !d.Declares(reflect.TypeFor[T]()) {
		var none T
		return none, false
	}
	return t, ok
}
