//go:build !linux && !darwin

package app

import "github.com/openvandra/vandra/internal/apppb"

func readHost(*apppb.MachineResources) {}
