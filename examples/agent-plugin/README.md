# Writing an agent plugin

An agent plugin connects a coding agent to Vandra. It is a program of its
own, in any language: the Node starts it and talks to it over its standard
input and output. The agents Vandra ships are plugins too.

This directory is a small complete one. Its "agent" repeats what it is told,
word by word, so you can see everything work without an account or a model.
It uses Go's standard library and nothing of Vandra's.

The protocol is still changing and carries no promise of compatibility.
When it changes, this example changes with it.

## Before you run one

**A plugin has no sandbox.** It runs as the user the Node runs as, and can
read, change and delete whatever that user can. **It inherits the Node's
whole environment**, including any keys and tokens set there. Add only
programs you trust, and do not log your environment.

## Try the example

You need Go 1.27, Node.js 24 and pnpm 11, and `vandra` built from this
checkout. In the checkout:

```sh
pnpm install
make web
go build -tags webui -o bin/vandra ./cmd/vandra
go build -o bin/agent-plugin ./examples/agent-plugin
```

### 1. Check it, with no Node

```sh
bin/vandra plugin check --prompt "hello from the check" bin/agent-plugin
```

It runs the plugin as a Node would, and prints a line for each step:

| Line   | Meaning                                                         |
| ------ | --------------------------------------------------------------- |
| `ok`   | It works.                                                       |
| `skip` | Not tried, as the plugin does not declare it.                   |
| `note` | A Node takes it, but it may not be what you meant.              |
| `FAIL` | A Node could not work with it. The command exits with an error. |

The check runs three turns. With a real agent they are real turns and cost
what its turns cost. `--cwd` chooses the directory the agent works in; it is
a temporary one otherwise.

### 2. Add it to a Node

Use a Node you can spare while you write a plugin. This starts one with
files and an address of its own:

```sh
bin/vandra node --dir /tmp/plugin-node --listen 127.0.0.1:7979
```

Open the link it prints in a browser. The page shows a code: allow it from
another terminal.

```sh
bin/vandra pair allow --dir /tmp/plugin-node 123456
```

Then, on the machine's page, under **Agents**:

1. Choose **Add agent**, then **Program path…**.
2. **Name** is what sessions show, such as `Echo`.
3. **Command** is the absolute path of `bin/agent-plugin`.
4. Leave **Arguments** empty and choose **Add**.

It is listed as ready once it has started. If it is not, the line says why.

Without the page, `--plugin` adds it as the Node starts:

```sh
bin/vandra node --dir /tmp/plugin-node --listen 127.0.0.1:7979 \
  --plugin "echo=$PWD/bin/agent-plugin"
```

The Node keeps what is added this way: it goes on running the plugin when
started without `--plugin`. To be rid of it, remove it on the machine's page.
Once the Node knows the name, `echo` here, `--plugin` no longer changes it:
another command given for it is ignored, and one removed does not come back.
To run another command, remove the agent and add it again on the page.

### 3. Run a turn

Start a session, choose the agent, and send a message. The reply appears
word by word. Stop a long one half way, and send another message: the
session goes on where it was.

### 4. Change it

Build it again, then choose **Check again** in the agent's menu on the
machine's page: the Node sees that the program changed and starts the new one.
It looks at the file that **Command** names. If that is an interpreter and
your script is an argument, a change to the script goes unseen: make the
script executable and name it instead, or restart the Node.

## How a turn works

```text
Node                                  Plugin
 │ initialize {protocol, dir}           │
 ├─────────────────────────────────────►│
 │◄──────── {protocol, permissions} ────┤
 │ turn {out, session, prompt}          │
 ├─────────────────────────────────────►│
 │◄──────── output/bind {out, native} ──┤  the agent's name for the session
 │◄──────── output/live {out, item} ────┤  shown while it is written
 │                                      │  … the agent writes its transcript
 │ transcript, read, stream             │
 ├─────────────────────────────────────►│  what the new lines mean
 │◄──────────────── {} (turn is over) ──┤
```

Three ideas carry most of it:

- **The transcript is the agent's.** The Node keeps no copy. The plugin says
  which file a session's transcript is, and turns its lines into items. The
  file only grows, by whole lines. A line must give the same items, with the
  same ids, each time it is read, whatever the lines around it.
- **Live items are for now, the transcript is for good.** Show what is being
  written with `output/live`. Give it the id it will have in the transcript,
  so the Node knows it is the same item. Otherwise name the live one in
  `replaces` when you send the final one.
- **The Node calls only what you declare.** An optional method belongs to a
  capability. Name those you have in `capabilities` as you answer
  `initialize`. What you leave out is simply not offered.

## What every plugin answers

| Method       | What to do                                                                                                                            |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------- |
| `initialize` | Refuse a `protocol` you do not speak. Keep `dir`: files of yours go there. Answer `protocol` and at least one level of `permissions`. |
| `turn`       | Run one turn, and answer when it is over. Call `output/bind` before the agent acts, if the session has no `native` yet.               |
| `transcript` | Answer the absolute path of the session's transcript. It need not exist yet.                                                          |
| `read`       | Read lines, of a `range` of a file or given as `lines`, into items.                                                                   |
| `stream`     | The same for a long range, as `stream/chunk` notifications.                                                                           |
| `history`    | List the agent's own sessions, newest first, at most `limit`.                                                                         |
| `detach`     | Let go of work that can go on without you. An agent that ends with the plugin has nothing to do.                                      |

Handle two notifications as well: `$/cancel` gives up a call, as when a
person stops a turn, and `stream/credit` makes room for another chunk.

[`agent_plugin.proto`](../../proto/vandra/app/v1/agent_plugin.proto) is the
whole protocol: each method, its messages, the capabilities and the kinds of
error. The items a transcript is made of are `Item` in
[`app.proto`](../../proto/vandra/app/v1/app.proto).

## Details that are easy to get wrong

- Messages are JSON-RPC 2.0, one JSON object a line, at most 64 MiB. Nothing
  else may go to standard output. Log to standard error: it goes to the
  Node's log.
- The JSON is protobuf's. Names are in lowerCamelCase, 64-bit integers are
  strings (`"from": "120"`), bytes are base64, and enums go by name. A field
  that is zero or empty is left out. Ignore fields you do not know.
- Answer calls in any order, and go on reading while you do. A turn may be
  waiting for an answer to `output/ask` while the Node reads the transcript.
- `read` in the answer of `read`, and in a chunk, is a `PluginLinesRead` in
  protobuf's binary form. Generated code makes this one call;
  [`items.go`](items.go) does it by hand.
- Begin at `from`, stop before `to`, and read at most `maxLines`: the Node
  goes on from where it last got to, and `to` may fall within a line.
- Answer every line read, with `size` counting its newline, also when it
  gives no items. Leave out a last line that is not finished.
- Send a chunk only when you have room: `window` to begin with, and one more
  for each credit. Beyond it, the Node gives the stream up. Send none
  without lines: answer the call once there are none left.
- A stopped turn answers with an error whose `data` is
  `{"kind": "canceled"}`. Write what was said until then first.
- The Node also runs your program alone with `--version`, with no input, to
  show its version. Print one and end, or at least end.
- When its standard input closes, the plugin has five seconds to end before
  the Node kills it.
- A plugin that ends is started again at the next call. Keep nothing you
  need in memory alone.

## Where to go from here

| File                             | What it shows                                       |
| -------------------------------- | --------------------------------------------------- |
| [`main.go`](main.go)             | `initialize` and a turn, with live items and a stop |
| [`rpc.go`](rpc.go)               | the conversation: calls both ways, cancel, credits  |
| [`transcript.go`](transcript.go) | the agent's records: `read`, `stream`, `history`    |
| [`items.go`](items.go)           | lines as items, in protobuf's binary form           |

To connect a real agent, replace the reply in `turn` with the agent's own
interface, and `transcripts` with the files it already writes. Never write
to those yourself. Then add capabilities one at a time, checking after each:
`models` and `commands` are the simplest.
