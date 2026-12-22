package plugin

import "errors"

// Device is a member of the Network as the roster has it now. The Node's
// command line and its desktop app are devices like any other.
type Device struct {
	// Key is its key in hex.
	Key string
	// Member says its membership has not lapsed; Temporary that it was
	// let in for a while and not kept.
	Member, Temporary bool
}

func (d Device) permanent() bool { return d.Member && !d.Temporary }

// Caller is who asks for a grant, a confirmation or a revoke: a device,
// the Node's command line included, or a token.
type Caller struct {
	Device *Device
	Token  string
}

func (c Caller) String() string {
	if c.Device != nil {
		return c.Device.Key
	}
	return "token:" + c.Token
}

// ErrNotPerson is an act only a person may take, asked by a token or by a
// device that is not a permanent member.
var ErrNotPerson = errors.New("plugin: a person's act, from a permanent device")

// canAct reports whether caller may take a person's act: grant, confirm,
// enable, install. A token never may.
func canAct(caller Caller) error {
	if caller.Device == nil || !caller.Device.permanent() {
		return ErrNotPerson
	}
	return nil
}
