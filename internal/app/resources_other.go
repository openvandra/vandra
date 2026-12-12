//go:build !linux && (!darwin || !cgo)

package app

import "github.com/Bowl42/vandra/internal/apppb"

func readHost(*apppb.MachineResources) {}
