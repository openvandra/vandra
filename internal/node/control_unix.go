//go:build !windows

package node

import "os"

func secureControlDir(string) error         { return nil }
func checkControlDir(string) error          { return nil }
func secureControlSocket(path string) error { return os.Chmod(path, 0o600) }

func checkControlPeer(string) error { return nil }
