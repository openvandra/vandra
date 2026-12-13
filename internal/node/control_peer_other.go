//go:build !windows && !darwin && !linux

package node

import "errors"

func controlPeerUID(int) (int, error) {
	return 0, errors.New("node: control peer credentials unavailable on this platform")
}
