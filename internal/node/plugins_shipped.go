package node

// plugins are the plugin processes a Node starts.
type plugins struct {
	routers   []RouterPlugin
	admission []AdmissionPlugin
	password  bool
}

// shipped adds the plugins Vandra ships to those configured. A witness
// runs no sessions, so it starts no router, and none of the shipped
// admission plugins: only those it was configured with.
func shipped(cfg Config, exe string) plugins {
	if cfg.Witness {
		return plugins{admission: cfg.AdmissionPlugins}
	}
	return plugins{
		routers:   append([]RouterPlugin{{ID: "sticky", Argv: []string{exe, "router-plugin", "sticky"}}}, cfg.RouterPlugins...),
		admission: append([]AdmissionPlugin{{ID: "oidc", Argv: []string{exe, "admission-plugin", "oidc"}}}, cfg.AdmissionPlugins...),
		password:  true,
	}
}
