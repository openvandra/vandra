//go:build !linux && !darwin

package app

import "github.com/Bowl42/vandra/internal/apppb"

func readHost(*apppb.MachineResources) {}
