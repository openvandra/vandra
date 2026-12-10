//go:build !windows

package agyacp

// Detach ends any in-flight plan read and lets go of agy's holder if a turn
// is running, or closes it if idle.
func (a *Agent) Detach() {
	a.plan.Close()
	a.Agent.Detach()
}
