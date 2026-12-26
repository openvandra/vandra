package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/admission"
	"github.com/openvandra/vandra/internal/app"
)

const minPassword, maxPassword = 8, 128

var ErrPasswordLength = fmt.Errorf("node: a password must be %d to %d bytes", minPassword, maxPassword)

// entry mirrors whether the password plugin is enabled; the hash belongs to
// the process. The same executable serves the shipped plugin.
type entry struct {
	plugin *admission.Plugin
}

func loadEntry(dir string) (*entry, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	p, err := admission.Start(context.Background(), "password", []string{exe, "admission-plugin", "password"}, dir)
	if err != nil {
		return nil, err
	}
	return &entry{plugin: p}, nil
}

func (e *entry) enabled() bool {
	if e.plugin == nil {
		return false
	}
	return e.plugin.Enabled()
}
func (e *entry) change(password string) error {
	if password != "" && (len(password) < minPassword || len(password) > maxPassword || !utf8.ValidString(password)) {
		return ErrPasswordLength
	}
	if e.plugin == nil {
		return errors.New("node: password plugin unavailable")
	}
	_, err := e.plugin.SetPassword(context.Background(), password)
	if err != nil {
		return err
	}

	return nil
}

type passwordControl struct {
	e       *entry
	changed func()
}

func (c passwordControl) SetPassword(password string) (bool, error) {
	if err := c.e.change(password); err == ErrPasswordLength {
		return false, fmt.Errorf("%w: %v", app.ErrPassword, err)
	} else if err != nil {
		return false, err
	}
	c.changed()
	return c.e.enabled(), nil
}
