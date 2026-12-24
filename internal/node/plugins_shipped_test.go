package node

import "testing"

// A witness starts no router and none of the shipped admission plugins;
// another Node starts the shipped ones beside its own.
func TestAWitnessStartsNoPlugins(t *testing.T) {
	cfg := Config{RouterPlugins: []RouterPlugin{{ID: "mine", Argv: []string{"r"}}}, AdmissionPlugins: []AdmissionPlugin{{ID: "mine", Argv: []string{"a"}}}}
	if p := shipped(cfg, "vandra"); len(p.routers) != 1 || p.routers[0].ID != "mine" || len(p.admission) != 2 || !p.password {
		t.Fatalf("a Node: %+v", p)
	}
	cfg.Witness = true
	if p := shipped(cfg, "vandra"); len(p.routers) != 0 || len(p.admission) != 1 || p.password {
		t.Fatalf("a witness starts %+v", p)
	}
}
