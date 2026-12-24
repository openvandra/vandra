# Unreleased

## Scheduled wakeups

The list of wakeups Claude Code 2.1.355 gives, some at a fraction of a
millisecond, is now read. Before, a session whose only ones were scheduled
by a subagent could be archived, and lost them.

An idle Claude Code process with wakeups known to be scheduled is now kept,
as they end with it: it is not ended to make room for another session, nor
once a restarted Node has taken it on, and it keeps running when the tools
it was started with change. A machine keeps one such
process for each GiB of memory, at least 32 and at most 112, and fewer
while many other sessions run. Past that, or while memory stays short, the
Node stops those unused the longest, never one at work, with background
tasks or about to wake. While memory stays short, an idle process known to
have nothing scheduled goes before one with wakeups, if one is found within
10 seconds; its session's next message starts another. The conversation
then says what wakeups were stopped, when they were due and how to get
them back, also where the command line or an agent reads it, and says so
if the list may be incomplete; where that cannot be written, the process
is kept. Clients from before this release do not show it, and guests are
not told.

On Windows the memory in use cannot be read, and 32 are kept whatever the
machine has. Updating Claude Code, or having Vandra update an agent, still
ends idle processes with their wakeups.

After the Node stops, as when the desktop app quits, a session with
wakeups lives on for up to about 31 minutes. What is due then still fires
and uses the account's quota. The first upgrade to this release is still
carried out by the old version on its way out, which ends idle sessions
with their wakeups.

Stopping a Claude Code process that does not answer now has a time limit.
Where it cannot be ended by then, or its agent cannot be found, the error
says so and it can be stopped again. One a restarted Node could not take
on is listed and can be stopped.

# 0.2.105

## Archiving

**Breaking change** — `session.archive` (CLI and API) and `session_archive` (MCP)
now refuse to archive a session with listed descendants by default. Review
the IDs and titles in the `has_descendants` error before retrying with
`"cascade": true`. Existing access and consent checks still apply.

Success returns `status: "archived"` and a `cascaded` array of IDs and titles
for newly archived descendants only. The `kept` array gives the ID, title
and reason for each listed descendant that stayed visible.
Sessions started independently on other Nodes are outside the tree.
An explicit cascade applies to the tree at execution time, including any
new descendants since the previous refusal. Guests cannot archive beyond
their share. The Web workspace lists descendant titles and IDs for
confirmation. The Node checks that exact set before cancelling the target
turn and again before archiving. A change between steps blocks the archive
but cannot restore a cancelled turn. Guests can only archive leaves.

Upgrade every Node before using the new clients, including Web, CLI and
MCP. A client connected directly to an old Node still gets that Node's
implicit cascade behavior. The updated Web uses a dedicated command that
old Nodes cannot run. Forwarding an archive between Nodes now requires
both ends to support explicit cascade. The forwarding Node checks the
target's capabilities before sending the command. Mixed versions refuse it
without retrying the old operation. Use a fresh CLI `--op` or HTTP
`Idempotency-Key` when changing the request after a refusal.

Agents that can wake independently must confirm that the session cannot
wake until restarted. Otherwise the target is refused with `not_idle` or,
for a descendant, left listed. The Node stops a resting Claude Code process
automatically once both the transcript and process report no background
work. If a Monitor is active or task status is unknown, let work finish
or wait for the transcript to load and retry. New work can prevent the
archive even after a resting process has stopped.
A Claude Code session with wakeups scheduled in its process, by
ScheduleWakeup, CronCreate or `/loop`, is refused or left listed the same
way, with the time when known. Let them finish, have the session cancel
them, or stop its process to drop them, then retry. The same goes for one
that scheduled some before and cannot say whether any are left. One that
ever made a `durable` schedule with CronCreate, which Claude Code saves in
the project and does not list, is kept until its process is stopped, even
if the schedule was cancelled since. Stopping the process leaves such a
schedule in the project, where another session there may run it. Stopping
the current turn to archive is refused in all these cases with the turn
left running. A descendant with watches or timers of its own is left listed
and keeps them.
The process of an archived session cannot be started until the session is
unarchived.

## Updates

On macOS and Linux, a Node now starts a downloaded release on its own, with
no agents, accounts or network, before installing it. A release that fails
is not installed and the running version carries on. This protects updates
made from 0.2.105 on, not the update to it. Nodes on Windows install
without this trial for now.

A release shown to be broken in two trial starts, one right after the
other, is refused on that Node, even if it is a required one, until someone
chooses **Try again** or runs `vandra update --retry-refused`. A newer
release is tried as usual. When the machine is at fault, as with a full
disk, nothing is refused: a required release is tried again later by
itself, any other when someone asks.

The machine's settings and `vandra update` say why a release was not
installed, also after a restart. `vandra update --json` adds a `failure`
object. API clients that retry a refused release set `retryRefused` and pass
the offer's `availableSha256` as `retrySha256`.

## Windows app

- Without the Microsoft Edge WebView2 Runtime the app used to end without a
  word. It now says the runtime is missing and offers Microsoft's download
  page. Any other failure of the web view is shown as well.
- The window opens clear of the taskbar and fits small screens. A position
  saved by an earlier version is moved into view.
- The uninstaller says that conversations, identity and settings stay on the
  PC, and where.

## Browser panel

On a slow or lossy connection, clicks and keys no longer wait behind stale
pointer moves and scrolling. A burst of delayed video is caught up with
instead of dropped, and a picture that stands still recovers by itself.

## Fixes

- Model prices load over slow connections that used to time out.
- Copied diagnostics name the release of the web client.
