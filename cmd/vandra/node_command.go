package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/node"
)

// nodeCommand is what `vandra node` was asked to run.
type nodeCommand struct {
	nodeOptions
	sessionLimits    func() app.SessionLimits
	web, log         *string
	invite, witness  *bool
	tethered         *bool
	plugins, acps    *stringFlags
	https            *node.HTTPSConfig
	relayURLs        *[]string
	routerPlugins    []node.RouterPlugin
	admissionPlugins []node.AdmissionPlugin
	providerPlugin   *app.ProviderPluginConfig
}

// parseNode reads and checks the options of `vandra node`, and does
// nothing else: a release is asked whether it accepts them while the Node
// they run is still up.
func parseNode(args []string, handling flag.ErrorHandling) (*nodeCommand, error) {
	fl := flag.NewFlagSet("node", handling)
	if handling == flag.ContinueOnError {
		fl.SetOutput(io.Discard)
	}
	o := &nodeCommand{nodeOptions: nodeFlags(fl), plugins: new(stringFlags), acps: new(stringFlags)}
	o.sessionLimits = sessionLimitFlags(fl)
	o.web = fl.String("web", "", "serve the web client from this directory instead of the built-in one")
	routers := new(stringFlags)
	fl.Var(routers, "router-plugin", "a router command, as id=command (repeatable)")
	admissions := new(stringFlags)
	fl.Var(admissions, "admission-plugin", "an admission plugin command, as id=command (repeatable)")
	fl.Var(o.plugins, "plugin", "an external agent plugin to offer, as id=command (repeatable)")
	fl.Var(o.acps, "acp", "an agent speaking the Agent Client Protocol to offer, as id=command (repeatable)")
	providerPlugins := new(stringFlags)
	fl.Var(providerPlugins, "provider-plugin", "an exclusive provider/1 plugin command, as id=command (at most one)")
	providerProxyAddr := fl.String("provider-proxy-addr", "", "optional loopback host:port override for the local provider proxy")
	o.invite = fl.Bool("invite", true, "print a pairing link at startup")
	o.witness = fl.Bool("witness", false, "run only for the Network's consensus group: no sessions, agents, Exit or plugins")
	o.log = fl.String("log", "", "write the log to this file, kept to a bounded size, instead of stderr")
	o.tethered = fl.Bool("stdin-tether", false, "stop when standard input closes, as when the app that started the Node exits, or says \"stop\"")
	if err := fl.Parse(args); err != nil {
		return nil, err
	}
	if addr := strings.TrimSpace(*providerProxyAddr); addr != "" {
		if err := app.ValidateProviderProxyAddr(addr); err != nil {
			return nil, err
		}
	}
	if len(*providerPlugins) > 1 {
		return nil, fmt.Errorf("at most one --provider-plugin may be configured (exclusive provider_plane slot)")
	}
	if len(*providerPlugins) == 1 {
		id, command, ok := strings.Cut((*providerPlugins)[0], "=")
		argv := strings.Fields(command)
		if !ok || id == "" || len(argv) == 0 {
			return nil, fmt.Errorf("invalid provider plugin %q", (*providerPlugins)[0])
		}
		o.providerPlugin = &app.ProviderPluginConfig{
			ID:        id,
			Argv:      argv,
			ProxyAddr: strings.TrimSpace(*providerProxyAddr),
		}
	}
	if *o.witness {
		if err := witnessOnly(fl); err != nil {
			return nil, err
		}
	}
	var err error
	if o.https, err = o.httpsConfig(); err != nil {
		return nil, err
	}
	if o.relayURLs, err = o.relayConfig(); err != nil {
		return nil, err
	}
	for _, spec := range *routers {
		id, command, ok := strings.Cut(spec, "=")
		argv := strings.Fields(command)
		if !ok || id == "" || len(argv) == 0 {
			return nil, fmt.Errorf("invalid router plugin %q", spec)
		}
		o.routerPlugins = append(o.routerPlugins, node.RouterPlugin{ID: id, Argv: argv})
	}
	for _, spec := range *admissions {
		id, command, ok := strings.Cut(spec, "=")
		argv := strings.Fields(command)
		if !ok || id == "" || id == "password" || len(argv) == 0 {
			return nil, fmt.Errorf("invalid admission plugin %q", spec)
		}
		o.admissionPlugins = append(o.admissionPlugins, node.AdmissionPlugin{ID: id, Argv: argv})
	}
	return o, nil
}

func (o *nodeCommand) management(signIn app.NativeSignIn) (*app.AgentManagement, error) {
	return agentManagement(*o.agents, *o.plugins, *o.acps, *o.dir, signIn)
}
