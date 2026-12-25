package bridge

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/internal/apppb"
)

func AllowsProtection(want apppb.ProtectionRequirement, level apppb.EngineProtection) bool {
	switch want {
	case apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_UNSPECIFIED:
		return true
	case apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_EPHEMERAL_OK:
		return level == apppb.EngineProtection_ENGINE_PROTECTION_PROTECTED_EPHEMERAL || level == apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED
	case apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_AT_REST_SEALED:
		return level == apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED
	}
	return false
}

func WritableVault(path string) bool {
	root, err := os.OpenRoot(path)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	if err = root.Mkdir("sealed", 0700); err != nil && !os.IsExist(err) {
		return false
	}
	dir := filepath.Join(path, "sealed")
	if len(RootID(dir)) == 0 {
		return false
	}
	f, err := os.CreateTemp(dir, ".probe-")
	if err != nil {
		return false
	}
	return errors.Join(f.Close(), os.Remove(f.Name())) == nil
}
