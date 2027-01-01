# Router plugins

A session routes bridged user turns through its router. `manual` (the default)
uses the model picker's selection without a process. A Network default is shared
between Nodes; `session.router` can override it, or clear the override with an
empty id. A router missing on a Node uses Manual there.

The shipped Sticky plugin runs in the Node. Its `inproc/1` manifest binds
`contributes.router.strategy` to `last-reachable` and declares the Providers
settings link. The Node publishes the instance ID and scope with the router.
Network bindings use the instance ID, and local commands use `id@node`.

External commands are
configured with repeatable `vandra node --router-plugin id=command` arguments,
just like admission commands. stdout is line-delimited JSON-RPC 2.0 only.

`initialize` receives `{}` and returns `{id, name, capabilities}`. The id must
match configuration. Capabilities are empty or `["content"]`; the UI marks
content-reading routers. Restarts must return the same identity and capabilities.

`route` receives `{candidates, previous?, pick, content?}`. Candidates have stable
opaque SHA-256 ids and name their Node, agent, provider (absent for its own
sign-in), and model (absent for its default). `reachable` is a discovery
observation, omitted when unknown. A reachable Node that no longer advertises
an engine or provider excludes that upstream from executable candidates; a previous custom model
is retained while its engine and provider remain available. `limits` contains locally observed provider
windows; `price` contains an advertised model's price string, when available.
Remote limits and upstream latency are not exposed by existing discovery and
are omitted. No account secrets are sent. `previous` is the previous user turn's
upstream id; `pick` is the user's selection and may be absent from executable
candidates when it is no longer advertised. The router is still consulted;
errors and invalid decisions still fall back to that pick. `content`, when declared, is the
BridgeTurn in protobuf JSON format, including its conversation, tools and items.
It is withheld from processes without the capability, even if supplied to the
supervisor by a caller.

The decision is `{candidate, fallbacks: [id, ...]}`. Every id must occur in the
request exactly once in the decision. Invalid decisions use the user's pick.
Ordered fallbacks are considered when the chosen candidate is explicitly
unreachable, before dispatch. The Node does not replay partially answered turns.
Concurrent requests during selection receive a busy response without queuing.
Tool continuations remain on the selected upstream for the rest of the user
turn. Existing bridge seeds and engine conversation handling carry switches.
The turn record retains the selected Node, agent, provider and model.

Calls have a three-second timeout; crash, garbage, timeout, busy or backoff use
the user's pick. Calls are serialized without queues. Processes restart on
demand with exponential backoff from three to thirty seconds. Requests/replies
are bounded below 8 MiB, candidates at 4096 and fallbacks at 16. Candidate ids
are exactly 64 lowercase hexadecimal characters. A request too large to route
uses the user's pick; candidate snapshots exceeding the count bound do too.
Content and candidate snapshots are never silently truncated.

Sticky retains the previous upstream if its reachability is healthy or unknown.
Only explicit unreachability triggers failover to the first reachable candidate,
with the remaining reachable choices as ordered fallbacks. Missing previous
candidates use the user's pick. Limits and prices never influence Sticky: it
never rotates subscription sign-ins because a usage window is exhausted.
