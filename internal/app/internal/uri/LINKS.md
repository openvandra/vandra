# vandra:// links

Every Vandra link has one grammar, read only by this package and its
TypeScript twin in `packages/app/src/links.ts`. Shells hand a link to the
web app as it is and never read it, so a new kind of link needs no new
shell. `testdata/vectors/uri/uri.json` holds the cases both readers must
agree on.

## Form

    vandra://<path>[#<fragment>]

- The path names what the link is, in one form only: lower-case type
  words, ids in full. The scheme and the first word are case-insensitive,
  as a host is; nothing else is.
- Secrets and optional data go only in the fragment, as `key=value` pairs
  joined by `&`. Keys are lower-case words; values are percent-encoded,
  everything but `A-Z a-z 0-9 - . _ ~` escaped. Writers put keys in the
  order listed below.
- No query, no user, no port on the root word.
- A link is at most 1024 bytes.

Ids are lower-case base32 without padding, 128 bits in 26 characters; a
Network and a Node's key are 256 bits in 52. Their unused last bits are
zero.

## Kinds

Resources, things of a Network:

    vandra://networks/<network>/nodes/<node>
      [/sessions/<id>[/threads/<id>|/messages/<id>]|/agents/<name>|/projects/<id>
       |/events/<seq>]

An agent's name is a lower-case word of letters, digits and `-`,
starting with a letter, at most 32 bytes. An event's seq is its place in
its Node's event log: decimal, from 1, with no leading zero, at most
2^64-1.

An invite, to pair a device with a Node or have a Node join its Network:

    vandra://networks/<network>/invites/<invite>#key=<node key>&secret=<secret>
      &at=<base url>&via=<relay url>&relay=<relay node>&open=<session>

- `key`, required: the Node's public key.
- `secret`: the invite's 256-bit secret. Without it the link knocks: the
  person at the Node lets the device in by its code. A knock's invite id
  names nothing the Node keeps; each knock link draws its own.
- `at`: where the Node is, `http://` or `https://` and a host, with an
  optional port and nothing after it.
- `via` and `relay`, together or not at all: a relay that reaches the Node
  (`ws://` or `wss://`, a host, optional port and path, perhaps ending in
  `/`), and the Node's id there.
- `open`: a session to open once let in; the invite lets one device in
  without a code.

A relay, offered to add:

    vandra://relays/<host>[:<port>][/<path>]

names the relay `wss://<host>[:<port>][/<path>]`. The host is lower case;
path segments are non-empty, of `A-Z a-z 0-9 - . _ ~`, and not `.` or
`..`; there is no trailing `/`.

The app itself, opened at nothing in particular:

    vandra://app

## The https twin

Every link has an https twin on a page that serves the web app:

    <page>/#/<path>[?<fragment>]

`<page>` is an origin, `http://` or `https://` with no path. The whole link
sits in the page's fragment, which browsers never send to a server. Shared
links and codes to scan use the twin; the page offers the `vandra://` form
to open in the app. Where an invite has no `at`, the twin's page is where
the Node is.

## Evolving

- A first word, or a type word under a known one, that is a lower-case
  word this version does not know makes the link unsupported, not
  malformed: the reader says it needs a newer Vandra and offers the
  update.
- Unknown fragment keys are ignored; a known key twice is malformed.
- An incompatible change takes a new type word. An existing word, or an
  existing fragment key, never changes what it means.
- The length bound holds for every kind.
