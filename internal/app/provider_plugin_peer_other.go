//go:build !darwin && !linux

package app

import "errors"

func unixPeerUID(int) (int, error) {
	return -1, errors.New("app: provider plugin peer credentials unavailable on this platform")
}
