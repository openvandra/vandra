# Conversation translation

Translation is off by default. In an existing conversation, choose the globe,
select your language and the agent language by their native names, then
choose a provider and model. Choose **Other…** for a language name or a
language tag. The Node stores the tag.
The initial languages are the interface language and English. The choice is
shared across devices. Switching languages, provider or model discards
cached translations for unsent drafts. The Node uses the new settings
for their next attempt. Failed messages still need your decision. A
change during a reply stops translation under the old settings. Previously
translated blocks remain available. New turns use the new settings.

Stopping an outgoing translation returns the original text and attachments
to the queue. Turning translation off holds unsent translation drafts there
as well. They stay on hold until you run them explicitly. With translation
off, choose **Send original** for the specific draft. You can also edit it,
remove it, or turn translation back on and run it. Each edit invalidates
the previous send choice. Failed messages can be edited or removed directly.

A message is a command only if it starts with a slash and its first word
names a command reported by the agent for this session. Other slash paths
are literals. Tool names are ordinary prose in both directions. Use paired
backticks or a code fence for commands that must stay byte-for-byte intact.

The Node protects code, URLs, paths, mentions, attachment names and
identifiers. An unpaired inline backtick covers just itself. A translation
may reorder placeholders, including at the start and end of a sentence,
but must use each exactly once. Keep word boundaries, except for a plural
s. Each nonempty line must still have content. The Node checks for
untranslated prose before and after restoring the literals. Close code
fences explicitly. When translating between different languages, an
unfinished outgoing block stops the send and asks you to close it unless
every nonblank line is clearly a simple code statement. With the same
language on both sides the Node skips translation and this fence check.
The Node rejects translations beginning with `<vandra-message`, even
after whitespace.

In either direction, ordinary digits in the source must occur in the
translation with the same value, including repeats. Comma grouping and
English or Chinese cardinal words from zero through twelve can match.
“Twice” can stand for 2. This check ignores extra numbers, numbers written
as words in the source, and numbers followed by hundred, thousand, million
or billion. It also skips numbers next to common Chinese scale, approximation,
date, time or ordinal markers, percent signs or units such as k, M and GB.
A wrong scale or unit can therefore pass. Use **Show sent text** on a
delivered message to verify important quantities. Put critical values
in paired backticks to preserve them exactly.

The bundled processor uses an existing **Chat Completions** endpoint, including
a local server configured without a key. No separate account is required.
Agent sign-ins, subscriptions, bridges and account pools are not used.
Changing the endpoint requires saving the settings again. Check who operates
the endpoint before enabling it, especially in a shared conversation.

## Reading replies

Switch between the original and the translation in the conversation.
Both use the same Markdown reader and sanitizer. The Node groups prose by
Markdown block. It protects formatting, link targets, inline code and code
blocks, then checks the structure after restoring them. A damaged table or
list stays in its original language with a failure notice. While the agent
is writing, the unfinished part remains visible after the completed blocks.

A display translation cannot embed media or activate app links, local file
previews or commands. Only explicit HTTP and HTTPS targets present in the
original can be followed. The original transcript is always available.

## Local CLI

Use the same Node directory as the session. To find endpoint and session ids,
use `vandra providers` and `vandra call sessions`. For example:

```sh
vandra translate --provider "$PROVIDER" --model "$MODEL" --mine zh --ai en on "$SESSION"
vandra translate show "$SESSION"
vandra translate off "$SESSION"
```

Use `--dir DIR` before the action for a different Node directory. The CLI
defaults to the language of LANG. Show returns settings, outstanding failure
ids and a bounded sample of recent display copies. An absent settings field
means off. The CLI prints message text when inspecting recent copies.

A failed translation leaves the original entry in place. Retry or explicitly
choose **Send original**. On the CLI use the failed entry's id and attempt
from show, with a fresh operation id for each new decision:

```sh
vandra call --op "$OP" queue.translate \
  "{\"session\":\"$SESSION\",\"id\":\"$ENTRY\",\"attempt\":\"$ATTEMPT\",\"original\":false}"
```

Set original to true only to intentionally send the original wording. Never
resubmit a message when delivery is uncertain. Inspect the transcript and the
recorded outcome first. A retry of a command must use the same operation id.
While the agent is accepting a steer, the sender sees a pending notice. A
lost acknowledgement leaves the queue paused. Dismissing the notice in the
current view does not change the receipt or retry the message.

## Privacy and cost

The selected endpoint receives prose from messages and replies. Recognized
literal text is replaced by numbered placeholders. Detection is heuristic.
Do not rely on it to redact secrets. Use inline code or fenced blocks for
ambiguous names and commands, including paths containing non-ASCII text.
Language detection uses script hints. Mixed-language text or languages
that share a script may cause an unnecessary request. Tool calls, tool
output, reasoning, approval requests, scheduled flow steps and token-sent
messages are outside the translation path. The agent sees the translated
prompt and writes its own transcript. Translations do not change permissions.

**There is no sandbox.** The bundled process runs with the Node user's access
and inherits its environment. It receives an endpoint key file path when
needed. Do not run untrusted processors. The Node discards this processor's
standard error and returns generic failures. Provider logging and billing
policies are independent. A local model also sees the text.

An outgoing prompt normally costs one extra call when translation is needed.
A reply costs about one call per completed translatable block. If validation
fails, the Node gives the model a short reason and retries once within the
original 20-second deadline. A transport failure does not trigger this retry.
Budget roughly 200 prompt tokens of overhead plus the text in each direction. With 0.5 seconds to first token
and 50 tokens per second, 100 output tokens add about 2.5 seconds. These are
estimates. An outgoing message can wait for one of 16 slots per provider
before its 20-second deadline starts. The Node retains up to
256 recent display copies within 384 KiB and 1024 block rows per session.
Eviction removes a whole message. The first block has a directory entry.
Each subsequent block has a separate row at its UTF-8 source byte offset.
Appending a block does not resend earlier blocks or the queue index.
Only membership changes update the directory. Size counters are private
to the Node. Older messages still have the agent transcript. The Node resumes
unfinished display work on restart using the recorded turn. Each reply
item uses at most the first 64 KiB and 64 blocks. Unprocessed text
remains in its original language. Scoped guests only get
copies that can be matched to visible text. Only a whole share can include
the original user wording of a delivered translation. An outstanding
steer notice is visible only to the sending guest on a whole share and
to the owner's devices. If identical steers cannot be matched reliably
after eviction, the client shows the text the agent received.

## text/1

The executable runs its bundled processor as `vandra text-plugin`. It uses the
agent plugin transport and process supervisor. Each line is a JSON-RPC 2.0
message in protobuf JSON. The Node calls initialize with
`{"protocol":"text/1"}` and expects the same value back. It then calls process
with a TextRequest and expects a TextResult containing text. Direction is
out for a prompt and in for a reply. Source and target are language codes.
Feedback on a retry is a fixed instruction and contains no model output.
The bundled adapter also takes model, baseUrl and optionally secretFile.
See [the messages](../../proto/vandra/app/v1/app.proto) and
[the adapter](../../cmd/vandra/translation_endpoint.go).

Honor `$/cancel`, stop on EOF and never write the request, response or
credentials to logs. A processor cannot make calls back to the host.
This interface is experimental. There is no external installation flow.
