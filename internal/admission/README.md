# Admission plugins

An explicitly enabled plugin vouches for an ordinary member knock. The Node
retains the keywire handshake, authenticated device identity, origin policy,
invites, human approval, roster records and revocation. Plugin replies cannot
select a role, grant expiry, temporary membership or an invite. Plugins receive
no private keys or Network state through the protocol.

A process speaks newline-delimited JSON-RPC 2.0 on standard input/output. Each
request has a positive integer `id`; its reply echoes it and has either `result`
or `error`. Lines are bounded to 8192 bytes. There are no notifications, reverse
requests or concurrent calls. A busy process refuses another call without
queuing. Standard error is discarded; evidence is never logged.

The Node first sends `initialize` with `{"dir":"..."}`. The password plugin
uses the existing Node directory for `password.json`; the file contains only a
salt and scrypt hash, with its existing format. The response is
`{"id":"password","name":"Node password","capabilities":["knock"]}`.
The id must match the configured id (1–64 lowercase ASCII letters, digits or
hyphens), the name is at most 128 bytes, and the only supported capability is
`knock`. External plugins receive their own state directory under
`admission/<id>`, rather than the Node directory. An unexpected identity or capabilities rejects initialization. An unavailable
plugin is skipped at startup; human approval remains available.

`verify` takes `{"evidence":"<base64>","device_public_key":"<64 hex digits>",
"origin":"https://example.test"}`. Evidence is at most 512 bytes and origin at
most 2048 bytes; origin is empty when the transport supplies none. The key is
the authenticated public key from keywire, never one supplied in pairing data.
The response is `{"allow":true,"subject":"..."}`. Both fields are required;
subject is UTF-8 and at most 128 bytes. The shared password has no individual
identity, so its subject is empty. The Node also checks that the final signed
metadata fits keywire's 256-byte limit.

Each call has a three-second timeout, shortened by cancellation. Timeout, crash,
malformed reply or an oversized line stops the process and denies automatic
admission. Denials, unavailable plugins and exhausted limits fall through to
the existing human approval gate. The gate's concurrency limit and cooldown
continue to apply. A stopped process restarts on its next use after exponential
backoff, starting at three seconds and capped at thirty seconds. A restarted
password process is queried for its live status before verification or password
management. Probe and discovery status reads use only an atomic cache, never
RPC or restarts; the last known value is preserved during backoff. Busy calls deny only that call and do not stop the process.
The core allows at most five failed or outstanding verify calls per minute
globally and per plugin, counting concurrent calls before dispatch and refunding
a successful verification in its original window. At most sixteen plugins can be
configured, including the shipped password plugin.

Only the password plugin implements `password.status` (empty params) and
`password.set` (`{"password":"..."}`). Each returns `{"enabled":true}`.
An empty password clears it; otherwise it must be valid UTF-8 of 8–128 bytes.
The existing application password control and published enabled flag remain in
place. The Node calls password verification only while that flag is enabled.

The executable serves the shipped process with `vandra admission-plugin password`.
External processes are enabled with repeatable `vandra node --admission-plugin
id=command` flags. Pairing data selects one with `{"admission":"id",
"evidence":"<base64>"}`. Existing clients continue to send `{"password":"..."}`;
the core routes that evidence to the reserved password id.

The Node signs the admitting plugin id and subject into the device's metadata;
human approvals carry neither. `vandra devices revoke --plugin <id>` revokes the
currently recorded devices for that plugin using ordinary roster revocation.
Disable the plugin first when preventing further admissions is also required.
HTTP redirect flows are outside this protocol.
