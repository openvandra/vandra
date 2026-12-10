package app

// What the model reads of each messaging tool. The routing advice in them
// matters: models otherwise message whatever session looks closest.

const listDescription = `List the other agent sessions you can message: on this machine and on the user's other machines (Nodes).
Each row has the session's uri (use it as "to"), title, project and its directory (cwd), agent, model, node and state (idle or working), the most recently changed first; "self" marks your own session. Its ref is how to mention it in what you write for the user: paste the ref unchanged where you name that session, as text and not in backticks or a code block, and the user sees it as a link to it.
scope: "project" (default) lists sessions in a project with the same name as yours, "node" this machine's, "network" every machine's. query filters by title or project.
If no session clearly matches what you need, do not message the closest-looking one: tell the user, or ask them which one.`

const listSchema = `{"type":"object","properties":{
"scope":{"type":"string","enum":["project","node","network"]},
"query":{"type":"string"}},"additionalProperties":false}`

const sendDescription = `Send a message to another session, given its uri from session_list. The session's agent sees it with its next turn, or starts one if idle.
reply: true when you need an answer: what its agent says last in that turn is returned to you as the reply. It waits up to wait_seconds (default 120, at most 3600); if the reply has not come by then, status is "working": carry on, and the reply reaches you later as a message, or call message_wait.
Do not ask a session someone is working in about something unrelated to its work. To get another model's opinion, use session_create instead of borrowing a session.
The result names the session it reached (title, project, agent, node): check it is the one you meant.
Status: "delivered", "working" (asked, no reply yet), "replied", "queued" (its machine is unreachable; it is tried again for a day), "refused" or "failed" (with error).`

const sendSchema = `{"type":"object","properties":{
"to":{"type":"string","description":"session uri"},
"text":{"type":"string"},
"reply":{"type":"boolean"},
"wait_seconds":{"type":"number","minimum":0,"maximum":3600}},"required":["to","text"],"additionalProperties":false}`

const waitDescription = `Wait for replies to messages you sent with reply: those named in messages (message uris), or all you have open.
Returns as soon as any is replied to or fails, when your user or another session says or has said something to you, or after timeout_seconds (at most 3600), with where each stands. If none is settled, something was said to you: it reaches you once this turn ends, so end it soon; later replies reach you as messages.
Prefer one long wait to many short ones. A reply returned here does not reach you again as a message.`

const waitSchema = `{"type":"object","properties":{
"messages":{"type":"array","items":{"type":"string"}},
"timeout_seconds":{"type":"number","minimum":0,"maximum":3600}},"required":["timeout_seconds"],"additionalProperties":false}`

const startDescription = `Start a new session and send it prompt: like message_send with reply, it waits up to wait_seconds (default 120) for the answer, which is what the new session says last in its first turn.
Use it when the user wants another agent or model's view, or a separate piece of work done; do not borrow a session someone else is working in for that.
When the user asks for another kind of agent, another model or provider, or a session on another machine, use this, not a subagent tool of your own nor that agent's command line run in a shell: a session started here is one the user sees, follows and can take over.
A <vandra-start uri="…" …/> tag in the user's message names a session to start: pass its uri as agent, and its provider, model, effort and cwd as they are, and omit node; the other attributes only describe it. Write the prompt yourself from what the user asked of it. The result's ref is how to mention the new session to the user.
node: the machine to start it on, by its name in session_list; default this one. On another machine, agent, provider, cwd and from are that machine's, and cwd is best taken from a session of it in session_list.
agent: the kind of agent (here %s; default the user's choice for started sessions, else your own). provider: the name of one of the user's providers to run it on, or "own" for the agent's own sign-in; omitted, it runs on the user's choice for that agent, else a session of your agent here runs as yours does, on your model unless model is given. via: instead of provider, to have the model answered by an agent of a machine of the Network (via.node, default this one), with its own sign-in or via.provider, one of that machine's; model is then that agent's. model and effort: only if the user named them, else omit; through a provider, an omitted model is the one last used through it.
from: a session uri on that machine to continue from, as a copy: your own to fork your conversation; its agent and directory are used. Without it, the session starts fresh in cwd (default your own directory here, or that machine's directory for sessions outside projects).
permission: one of that agent's level ids, as listed with it above, only if the user named one, else omit: it then runs at the level nearest yours, its riskiest that is not riskier than yours. Do not pass a lower one to be careful: what a lower level cannot do on its own it asks the user for, and the user follows the work in that session anyway. Never riskier than yours.
child: true (default) keeps it under your session, where the user sees it and you can stop and change it; false makes it a session of its own, which you can stop or change only as the user allows.
A session you started can start one more, no deeper. To ask a child more of the same work, such as a review again after changes, send it with message_send rather than starting another. Once a child has done what you started it for and you need nothing more of it, archive it with session_archive.`

const startSchema = `{"type":"object","properties":{
"prompt":{"type":"string"},
"title":{"type":"string","description":"a few words naming the work, shown in the user's lists; default the prompt's first line"},
"node":{"type":"string"},
"agent":{"type":"string","description":"kind of agent, or an agent uri from a vandra-start tag"},
"provider":{"type":"string"},
"model":{"type":"string"},
"effort":{"type":"string"},
"from":{"type":"string","description":"session uri"},
"permission":{"type":"string"},
"cwd":{"type":"string"},
"child":{"type":"boolean"},
"via":{"type":"object","properties":{"node":{"type":"string"},"agent":{"type":"string"},"provider":{"type":"string"}},"required":["agent"],"additionalProperties":false},
"wait_seconds":{"type":"number","minimum":0,"maximum":3600}},"required":["prompt"],"additionalProperties":false}`

const updateDescription = `Change a session: its title, provider, model, effort or permission. Only what you pass changes.
Your own session and those you started (or they started) change at once; any other only once the user allows it when asked, so change one only when the user asked you to. If they do not, it is refused (declined).
provider: the name of one of the user's providers; "" for the agent's own. model and effort: "" for the agent's default. A change of provider, model or effort takes effect from the session's next turn, not the one running.
permission: a level id of that session's agent, never riskier than your own level.
Change only what the user asked for. Returns where the session now stands.`

const updateSchema = `{"type":"object","properties":{
"session":{"type":"string","description":"session uri; default your own"},
"title":{"type":"string"},
"provider":{"type":"string"},
"model":{"type":"string"},
"effort":{"type":"string"},
"permission":{"type":"string"}},"additionalProperties":false}`

const stopDescription = `Stop the running turn of a session. One you started (or one it started) stops at once; any other only once the user allows it when asked, so stop one only when the user asked you to. Returns its previous status.`

const archiveDescription = `Archive a session: take it, and the sessions it started, out of the user's lists, keeping it whole, to be found and reopened. Archive a child you started once you need nothing more of it, so it does not stay in the user's lists. One you started (or one it started) is archived at once; any other only once the user allows it when asked, so archive one only when the user asked you to. A session that is working is not archived: stop it first with turn_cancel if you mean to.`

const stopSchema = `{"type":"object","properties":{
"session":{"type":"string","description":"session uri"}},"required":["session"],"additionalProperties":false}`

const readDescription = `Read another session's conversation, given its uri: the uri of a <vandra-ref uri="…" …/> tag or vandra:// link the user gives you, or a uri from session_list. A tag's other attributes are what the session was called when it was written, not what it holds now. Use it when the user links a session or asks about another conversation. It only reads: the other session is not told; use message_send to message it.
Returns its title, project, agent and node, its ref (paste it unchanged to mention the session to the user), and its latest turns (user, assistant, tool calls and results, long ones cut) in order. If there is more, pass the returned before to read the turns just earlier. limit: transcript items read per call (default 40, at most 200).`

const readSchema = `{"type":"object","properties":{
"session":{"type":"string","description":"session uri"},
"before":{"type":"string","description":"cursor from a previous read"},
"limit":{"type":"integer","minimum":1,"maximum":200}},"required":["session"],"additionalProperties":false}`
