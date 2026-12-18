package plugin

// Tier is how much confirmation a grant of a permission needs.
type Tier int

const (
	// Standard: a person's command is enough.
	Standard Tier = iota + 1
	// Elevated: the person also types the instance id, having been shown
	// the risk.
	Elevated
	// Critical: as elevated, proposed then confirmed once, with an expiry
	// unless permanence is typed, and an audit of every use.
	Critical
)

func (t Tier) String() string {
	switch t {
	case Standard:
		return "standard"
	case Elevated:
		return "elevated"
	case Critical:
		return "critical"
	}
	return "unknown"
}

// Permission is what the kernel lets an instance do once granted.
type Permission struct {
	Name string
	Tier Tier
	// Risk is shown before a person grants it.
	Risk string
	// Offered is false for a permission no protocol carries yet: a grant
	// of it is refused.
	Offered bool
	// AccessDeciding marks a permission whose use can let a person, a
	// device or a request through: only a person configures an instance
	// holding one.
	AccessDeciding bool
	// MaxAge says the grant carries a max_age, at most a day.
	MaxAge bool
	// EveryUse audits every use, as of every critical permission.
	EveryUse bool
}

// permissions are the plugin permissions the kernel knows. Permissions of
// tokens and devices (plugins.manage, prompts.answer, secrets.reveal,
// links.auto_open) are not a plugin's and are not here.
var permissions = func() map[string]Permission {
	list := []Permission{
		{Name: "api.read", Tier: Standard, Offered: true, Risk: "read the Network's catalogue methods tagged metadata"},
		{Name: "api.message", Tier: Standard, Offered: true, Risk: "send messages through the catalogue"},
		{Name: "api.control", Tier: Standard, Offered: true, Risk: "control sessions through the catalogue"},
		{Name: "content.read", Tier: Standard, Offered: true, Risk: "read turn content, message text and titles"},
		{Name: "content.write", Tier: Critical, Risk: "rewrite the message it routes"},
		{Name: "tools.provide", Tier: Standard, Offered: true, Risk: "offer tools to agents"},
		{Name: "commands.provide", Tier: Standard, Offered: true, Risk: "register commands"},
		{Name: "views.post", Tier: Standard, Offered: true, Risk: "post cards and views"},
		{Name: "prompts.open", Tier: Standard, Offered: true, Risk: "open prompts"},
		{Name: "approvals.decide", Tier: Standard, Offered: true, AccessDeciding: true, Risk: "decide permission requests inline"},
		{Name: "requests.answer", Tier: Standard, Offered: true, AccessDeciding: true, Risk: "answer pending permission requests as a reviewer"},
		{Name: "approvals.stop", Tier: Elevated, Offered: true, Risk: "answer a request with reject-and-stop"},
		{Name: "approvals.remote", Tier: Elevated, Risk: "decide requests of sessions on other Nodes"},
		{Name: "approvals.remember", Tier: Critical, Offered: true, Risk: "pick a remember or always option, allowing later requests unasked"},
		{Name: "levels.raise", Tier: Critical, Offered: true, AccessDeciding: true, Risk: "raise a session's permission level"},
		{Name: "approvals.allow_stale", Tier: Critical, Offered: true, MaxAge: true, Risk: "allow requests on a Node cut off from the Network's current policy"},
		{Name: "approvals.fail_open", Tier: Critical, Offered: true, Risk: "a timeout, crash or invalid reply of this approver counts as allow"},
		{Name: "admission.vouch", Tier: Standard, Offered: true, AccessDeciding: true, Risk: "vouch for devices asking to join"},
		{Name: "admission.http", Tier: Standard, Offered: true, AccessDeciding: true, Risk: "serve pages to browsers that are not signed in"},
		{Name: "admission.vouch_stale", Tier: Critical, Offered: true, AccessDeciding: true, MaxAge: true, Risk: "vouch on a Node cut off from the Network's current policy"},
		{Name: "admission.auto_admit", Tier: Critical, Offered: true, AccessDeciding: true, Risk: "admit devices without a person's approval"},
		{Name: "notices.policy", Tier: Standard, Offered: true, Risk: "decide which events become notices"},
		{Name: "notices.deliver", Tier: Standard, Offered: true, Risk: "deliver notices on its channel"},
		{Name: "notices.content", Tier: Elevated, Offered: true, Risk: "put links, message text or request content in notices"},
		{Name: "events.read", Tier: Standard, Offered: true, Risk: "follow the events feed"},
		{Name: "events.own", Tier: Standard, Offered: true, Risk: "receive the events it caused"},
		{Name: "secrets.write", Tier: Standard, Offered: true, Risk: "store secrets it generates"},
		{Name: "config.write", Tier: Elevated, Offered: true, Risk: "change its own configuration"},
		{Name: "config.detailed_errors", Tier: Standard, Offered: true, Risk: "show its configuration errors to people"},
		{Name: "autonomous", Tier: Elevated, Offered: true, Risk: "act with no person or session behind the action"},
		{Name: "guests.serve", Tier: Elevated, Offered: true, Risk: "serve guests' turns and show its contributions to guests"},
		{Name: "calls.retry", Tier: Elevated, Offered: true, EveryUse: true, Risk: "have the kernel send one of its unknown calls again"},
		{Name: "ops.ack", Tier: Standard, Offered: true, Risk: "acknowledge its own unknown operations"},
		{Name: "plugins.call", Tier: Elevated, Offered: true, Risk: "call other plugins' tools and commands"},
		{Name: "contributes.extend", Tier: Elevated, Risk: "contribute beyond its manifest"},
		{Name: "families.define", Tier: Elevated, Risk: "define a tool family"},
		{Name: "commands.to_agent", Tier: Elevated, Offered: true, EveryUse: true, Risk: "send a command's output to the session's agent"},
		{Name: "drain.write", Tier: Elevated, Offered: true, Risk: "finish writes in flight while being stopped for an upgrade"},
		{Name: "cleanup.call", Tier: Elevated, Offered: true, Risk: "withdraw its prompts and remove its cards during cleanup"},
		{Name: "plugins.auto_upgrade", Tier: Elevated, Risk: "upgrade itself without a person"},
		{Name: "api.manage", Tier: Critical, Offered: true, Risk: "call management methods of the Network"},
		{Name: "audit.append", Tier: Standard, Risk: "add its own records to the audit log"},
		{Name: "transcripts.write", Tier: Critical, Risk: "change an agent's transcript"},
		{Name: "exit.observe", Tier: Critical, Risk: "see turns borrowed through an Exit"},
	}
	m := make(map[string]Permission, len(list))
	for _, p := range list {
		m[p.Name] = p
	}
	return m
}()

// LookupPermission answers the permission named name.
func LookupPermission(name string) (Permission, bool) {
	p, ok := permissions[name]
	return p, ok
}
