# Connect a script or MCP client to Vandra

The CLI, HTTP and MCP examples were tested with Vandra v0.2.83.
Start with a running Node and a permanently
paired device. The [user manual](user.md) shows how to set up a simulated
agent and create a conversation. The API calls a conversation a _session_.

## Choose a token

In **Settings → Access tokens → New token**, name the integration and set
its expiry. Pick **Read** and **One machine** for the examples below.
Select the machine where you created the conversation. Copy the token
when it appears. You cannot display the secret again.

**Reaches** limits which sessions the caller can access.

| Scope            | Sessions in reach                                                                                              |
| ---------------- | -------------------------------------------------------------------------------------------------------------- |
| One conversation | Only the selected session on its machine                                                                       |
| One project      | Non-scratch sessions on that machine whose working directory or checkout is at or below the selected directory |
| One machine      | Sessions on that Node                                                                                          |
| Whole Network    | Sessions across all Nodes in the Network                                                                       |

**Level** limits the actions within that scope. Each level includes the
previous one, subject to the same scope restrictions.

| Level   | What the caller can do                                                                                                                                                                                 |
| ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Read    | List sessions, read transcripts and follow events                                                                                                                                                      |
| Message | Send messages in existing sessions, edit queued messages and stop turns                                                                                                                                |
| Control | Create, change and archive sessions, start or stop agent processes and answer an agent’s questions and permission requests for its own turn                                                            |
| Manage  | **High privilege.** With machine or Network scope, change the Node’s compaction policy and check or install signed updates. Only whole-Network scope can update all owner Nodes with `node.updateAll`. |

A one-conversation token cannot create sessions. Even with **Manage**,
a token cannot use `request.answer` to choose the settings for an agent’s
proposed session or approve an action on another session. Use a paired
device for those decisions and for requests for secrets.

On Nodes that support link prompts, a **Read** token can use `prompt.list`
to check the status of a sign-in link within its scope. The response omits
the URL and the prompt text. Only a permanently paired device can open or
dismiss the link through `prompt.answer`.

For `node.checkUpdate`, `node.installUpdate` and `node.updateAll`, include
an `operationId` in the request body and reuse it for retries of that operation.

A message can prompt real work on the machine. Grant the narrowest scope
and level you need, and use a separate token for each integration. If a
token leaks, choose **Revoke**. Revocation reaches connected Nodes
immediately and offline Nodes when they reconnect.

## Make your first call

Run these examples in Bash on the Node computer with `vandra` on your
PATH. The prompt hides the token. Keep it out of command arguments,
source files and logs.

```bash
export VANDRA_NODE=http://127.0.0.1:7878
read -rsp 'Vandra token: ' VANDRA_TOKEN
echo
export VANDRA_TOKEN
vandra api session.list '{"limit":5}'
vandra api events --limit 10
```

The first command lists up to five recent sessions. Use a returned
`uri` to identify a session across machines. The second reads a batch of
events. To continue, run `vandra api events --cursor "$cursor" --limit 10`
with the previous response's `cursor` saved in that variable.

If the Node lists `/api/token.self` in its OpenAPI document, run
`vandra api token.self '{}'` in the same shell to check the token’s level,
scope and expiry. The response omits the secret but may include a private
project path. The examples above also work without this newer method.

Both `vandra api` and `vandra mcp` default to the local address above.
Use `VANDRA_NODE` or `--node` with the HTTPS base URL of a remote Node
you trust. The CLI accepts plain HTTP only on loopback. A pairing link
contains an invitation and is unsuitable as the base URL.

## Call the HTTP API from Python

Send `Authorization: Bearer <token>` on every request. Use
`GET /api/openapi.json` to find methods available at your token's level.
Call a method with `POST /api/<method>` and a JSON object, using `{}`
for no arguments. The Node checks the scope on each call.

With the variables above still exported, run this Python 3 example.
It checks the schema and prints each session's URI and state.

```bash
python3 - <<'PY'
import http.client
import json
import os
from urllib.parse import urlsplit

node = urlsplit(os.environ["VANDRA_NODE"])
if node.scheme == "https":
    connection = http.client.HTTPSConnection(node.hostname, node.port, timeout=15)
elif node.scheme == "http" and node.hostname == "127.0.0.1":
    connection = http.client.HTTPConnection(node.hostname, node.port, timeout=15)
else:
    raise SystemExit("Use the local Node or HTTPS")

def request(method, path, body=None):
    headers = {"Authorization": "Bearer " + os.environ["VANDRA_TOKEN"]}
    if body is not None:
        headers["Content-Type"] = "application/json"
    connection.request(method, path, body, headers)
    response = connection.getresponse()
    if response.status != 200:
        raise SystemExit(f"HTTP {response.status}")
    return json.load(response)

path = "/api/session.list"
if path not in request("GET", "/api/openapi.json")["paths"]:
    raise SystemExit("session.list is unavailable")
result = request("POST", path, '{"limit":5}')
for session in result.get("sessions", []):
    print(session["uri"], session["state"])
if result.get("partial") or result.get("unreachable"):
    print("Some sessions could not be listed")
connection.close()
PY
```

An empty list is normal before you create a session. For failures,
inspect the response's `code` and `message`. Check the token and expiry
for HTTP 401, permissions and transport for 403, and back off for 429.
For a command that changes state, set a fresh `Idempotency-Key` header
and reuse it only for retries of that same command. For `plugin.*`
methods, use a single key of 1 to 64 ASCII letters, digits, dots, hyphens
or underscores. To look up the retained local result, pass that key
(for example, `run.1`) as `op` to `plugin.op` with the same token.
Other methods still accept keys such as `session:create:1`.

## Follow changes

- **Poll** with `GET /api/events?limit=10`. Process the `events` array,
  then save the opaque `cursor`. URL-encode it in the next request as
  `?limit=10&cursor=...`. The first request starts at the beginning of
  the retained feed.
- **Stream** with `GET /api/events` and `Accept: text/event-stream`.
  Parse each server-sent event's `data` as JSON. On reconnect, send the
  last processed `id` as `Last-Event-ID`. It takes precedence over the
  query cursor. Ignore heartbeat comments.
- **Recover** after a batch with `reset: true` or a stream's `reset`
  event by reading current session state again. A gap can mean missing
  events. An `unreachable` Node may still have active sessions.

## Connect an MCP client

Configure a stdio server with command `vandra` and arguments `["mcp"]`.
Set `VANDRA_TOKEN` through the client's secret settings and pass
`VANDRA_NODE` in its environment. Restart the server after changing tokens.
It reads the schema at startup. Method names become tool names with dots
replaced by underscores, so `session.list` becomes `session_list`.

This minimal Python 3 client starts the server, negotiates the protocol,
checks the tool list and calls the read-only tool. Run it in the same shell.

```bash
python3 - <<'PY'
import json
import subprocess

with subprocess.Popen(["vandra", "mcp"], stdin=subprocess.PIPE,
                      stdout=subprocess.PIPE, text=True) as server:
    def send(method, params, number=None):
        message = {"jsonrpc": "2.0", "method": method, "params": params}
        if number is not None:
            message["id"] = number
        print(json.dumps(message), file=server.stdin, flush=True)
        if number is not None:
            reply = json.loads(server.stdout.readline())
            if "error" in reply:
                raise SystemExit(reply["error"])
            return reply["result"]

    send("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                        "clientInfo": {"name": "example", "version": "1"}}, 1)
    send("notifications/initialized", {})
    tools = send("tools/list", {}, 2)["tools"]
    if not any(t["name"] == "session_list" for t in tools):
        raise SystemExit("session_list is unavailable")
    result = send("tools/call", {"name": "session_list", "arguments": {"limit": 5}}, 3)
    if result.get("isError"):
        raise SystemExit(result["content"][0]["text"])
    print(result["content"][0]["text"])
PY
```

For clients that support Streamable HTTP, the Node also accepts MCP
requests at `/mcp` with the same bearer token over HTTPS. When finished
with the examples, run `unset VANDRA_TOKEN VANDRA_NODE` and revoke the
test token.
