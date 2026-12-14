package testwait

import "testing"

func Shell(t *testing.T, finish string) (string, func() []int) {
	t.Skip("test command uses sh")
	return "", nil
}

func CheckGone(t *testing.T, ids []int) {
	t.Skip("test command uses sh")
}
