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
hyphens), the name is at most 128 bytes, and supported capability lists are
`["knock"]` and `["knock", "http"]`. External plugins receive their own state directory under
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

Plugins declaring `http` also receive `http` calls for `/auth/<id>/…`.
The request contains `method`, `uri` (path and query), `host`, `secure`,
`remote_addr` (the socket peer, never a forwarded address), `header` and
base64 `body`. Only GET, POST and OPTIONS are accepted. The URI is at most
2048 bytes, host 256 bytes, peer 128 bytes, body 2048 bytes and headers
3072 bytes in total. Request headers are limited to Origin, Cookie and
Content-Type; credentials and forwarded IP headers do not cross the boundary.
The response contains `status` (200–599), `header` and base64 `body` (2048
bytes maximum). Response headers are limited to Content-Type, Location,
Set-Cookie, Cache-Control, Referrer-Policy, Vary and the three CORS headers
Access-Control-Allow-Origin, Access-Control-Allow-Methods and
Access-Control-Allow-Private-Network. Header values cannot contain line breaks
or NUL; the same 3072-byte header bound and 8192-byte wire-line bound apply.
There is no verdict or invite in an HTTP response.

One HTTP request per plugin is allowed, including body reading, with no queue.
Body reading has a three-second deadline; the whole request context also has
a three-second deadline, shortening the existing RPC timeout. Verification
and HTTP calls share the process's single-call slot. Cancellation or timeout
stops the process and loses its ephemeral flows; the usual backoff applies.
The Node forces no-store and nosniff, and supplies Vandra-Network and
Vandra-Node response headers with the public handshake target, exposing them
to the plugin's permitted browser origin. When an HTTP plugin is enabled,
HTTPS browser knocks are available for ordinary members; plugin verification
still decides admission, and denials still use the bounded human approval gate.

The second shipped plugin runs as `vandra admission-plugin oidc`. Setting
VANDRA_OIDC_ORIGIN enables it; all configuration, provider secrets and subject
allowlists are parsed inside that process. Invalid configuration rejects
initialization. Raw OIDC client secrets are excluded from other admission
plugins and removed from the Node environment after plugin startup; the OIDC
supervisor retains its launch environment for restart. Secret files are preferred.
The plugin gets no keys or Network state.

OIDC returns to the initiating web client with a one-minute receipt. That client
redeems it with its saved S256 verifier and receives one-minute, single-use
knock evidence. `verify` consumes that evidence only for its bound browser
origin and returns `provider:subject`. The Node grants ordinary membership
and records that identity through the existing admission path. No invite is
minted. Pending state, nonce, S256 verifier, provider, return origin, browser
challenge and five-minute expiry are sealed in a Secure/HttpOnly/SameSite=Lax
`__Host` cookie, with no Domain attribute and Path=/ as that prefix requires.
AES-GCM authenticates the Node origin and provider callback path as additional
data. The random 256-bit key is stored as `cookie.key` with mode 0600 in the
plugin's state directory. An invalid existing key fails initialization.
Unauthenticated starts allocate no server-side pending state, including when
all clients share a reverse proxy's socket address. Only successfully verified
callbacks enter the separate 64-entry consumed-state set until their cookie
expiry. Replays and a full set fail closed. Approved receipts and evidence
share their own 64-slot pool. Provider bodies are capped at 1 MiB, provider
requests time out, and each HTTP operation has a 2.5-second plugin deadline.
ID tokens must have an iat no more than thirty seconds in the future, as well
as passing issuer, audience, signature, expiry, nonce and subject checks.
