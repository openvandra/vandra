#!/bin/sh
# test-macos.sh drives the macOS app's test build against a throwaway Node
# with the fake agent: the first launch, the app device, the native folder picker, a conversation,
# notices, search, a plan, a subagent, a request, an interrupting message,
# an add-relay link, a crash of the Node, appearance, joining another
# Network from an invite link, quitting, and relaunching after a bundle
# replacement while the Node could not start. Snapshots of the web view land in
# bin/macos-test; everything else the run makes is removed after.
set -eu
cd "$(dirname "$0")/.."

VANDRA_AUTOMATION=1 scripts/build-macos.sh >/dev/null 2>&1
work=$(mktemp -d /tmp/vandra-macos.XXXXXX)
out=bin/macos-test
rm -rf "$out" && mkdir -p "$out" "$work/auto" "$work/orchard/rows"
printf 'north first\n' >"$work/orchard/rows/planting-plan.md"
app=bin/VandraTest.app/Contents/MacOS/Vandra
pid=""
dial=""
other=""
# reset removes what the test app leaves outside the work directory.
reset() {
  security delete-generic-password -a com.apple.WebKit.WebCrypto.master+dev.vandra.app.test >/dev/null 2>&1 || true
  defaults delete dev.vandra.app.test >/dev/null 2>&1 || true
  rm -rf "$HOME/Library/WebKit/dev.vandra.app.test" "$HOME/Library/Caches/dev.vandra.app.test" \
    "$HOME/Library/Preferences/dev.vandra.app.test.plist" \
    "$HOME/Library/Saved Application State/dev.vandra.app.test.savedState"
}
cleanup() {
  if [ -n "$other" ]; then
    kill "$other" 2>/dev/null || true
    wait "$other" 2>/dev/null || true
  fi
  if [ -n "$dial" ]; then
    kill "$dial" 2>/dev/null || true
    wait "$dial" 2>/dev/null || true
  fi
  if [ -n "$pid" ]; then
    echo "--- node log" >&2
    tail -20 "$work/logs/node.log" >&2 || true
    kill "$pid" 2>/dev/null || true
    sleep 2
  fi
  reset
  /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister \
    -u bin/VandraTest.app >/dev/null 2>&1 || true
  rm -rf "$work" bin/VandraTest.app
}
trap cleanup EXIT

# ask sends one request and prints its result, failing on an error. The
# count is kept in a file: ask runs in command substitutions.
echo 0 >"$work/count"
ask() {
  n=$(($(cat "$work/count") + 1))
  echo $n >"$work/count"
  req="$work/auto/$(printf %03d $n)"
  printf %s "$1" >"$req.req"
  i=0
  while [ ! -f "$req.out" ]; do
    i=$((i + 1))
    [ $i -gt 300 ] && { echo "no answer to: $1" >&2; exit 1; }
    sleep 0.1
  done
  res=$(cat "$req.out")
  case "$res" in error*) echo "failed: $1 -> $res" >&2; exit 1 ;; esac
  [ -f "$req.png" ] && mv "$req.png" "$out/$2.png"
  echo "$res"
}
# until waits for a page condition, given as a JavaScript expression.
until_() {
  i=0
  while r=$(ask "return Boolean($1)") && [ "$r" != "ok 1" ]; do
    i=$((i + 1))
    if [ $i -gt 100 ]; then
      echo "timed out waiting for: $1" >&2
      ask 'return document.body.innerText' >&2 || true
      ask snapshot failure >/dev/null || true
      exit 1
    fi
    sleep 0.2
  done
  [ "$r" = "ok 1" ] || exit 1
}
text() { echo "document.body.innerText.includes($(printf %s "$1" | sed 's/.*/"&"/'))"; }
node_pid() { pgrep -f "VandraTest.app/Contents/Helpers/vandra node --dir $work/state" || true; }

# Start without preferences or web data left by an earlier test run.
reset

VANDRA_DIR="$work/state" VANDRA_SCRATCH="$work/scratch" VANDRA_LOGS="$work/logs" VANDRA_LISTEN=127.0.0.1:7985 VANDRA_AGENTS=fake \
  VANDRA_AUTOMATION="$work/auto" "$app" >"$work/app.out" 2>&1 &
pid=$!

echo "asks on first launch, then starts a new Network on this Mac"
sleep 1
until_ "$(text "Start on this Mac")"
[ ! -e "$work/state/identity.json" ] || { echo "the Node started before the choice" >&2; exit 1; }
ask snapshot first-launch >/dev/null
ask '[...document.querySelectorAll("button")].find(b => b.textContent === "Start on this Mac").click(); return true' >/dev/null

echo "uses the app device and shows the workspace"
# A script run while the page still loads may never answer.
i=0
until grep -q "app device key made" "$work/logs/node.log" 2>/dev/null; do
  i=$((i + 1)); [ $i -gt 200 ] && { echo "no app device" >&2; exit 1; }; sleep 0.1
done
app_key=$(bin/VandraTest.app/Contents/Helpers/vandra devices --dir "$work/state" | awk '$2 == "app" {print $1}')
[ "$(printf '%s\n' "$app_key" | wc -w)" -eq 1 ] || { echo "expected one app device" >&2; exit 1; }
app_key_file=$(shasum -a 256 "$work/state/app-device.json" | awk '{print $1}')
! grep -q "pairing approved" "$work/logs/node.log" || { echo "app paired with an invite" >&2; exit 1; }
# The first launch opens the devices that can reach this Mac.
until_ "$(text "Scan with your phone")"
ask snapshot first-devices >/dev/null
ask '[...document.querySelectorAll("button")].find(b => b.textContent === "Later").click(); return true' >/dev/null
until_ "$(text "Add project")"
ask "appearance:light" >/dev/null
ask "size:1280x820" >/dev/null
sleep 0.5
ask snapshot light >/dev/null

echo "opens the search with command-K, and closes it"
ask "key:cmd+k" >/dev/null
until_ 'document.activeElement?.closest("[role=dialog]")'
ask 'document.activeElement.dispatchEvent(new KeyboardEvent("keydown", {key: "Escape", bubbles: true})); return true' >/dev/null
until_ '!document.querySelector("[role=dialog]")'

echo "adds a project from the project list, browsing the Node's folders"
ask 'document.querySelector("[aria-label=\"Add project\"]").click(); return true' >/dev/null
until_ 'document.querySelector("[role=dialog] [data-slot=command-input]")'
ask "const e = document.querySelector(\"[role=dialog] [data-slot=command-input]\"); Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, \"value\").set.call(e, \"$work/orchard\"); e.dispatchEvent(new Event(\"input\", {bubbles: true})); return true" >/dev/null
until_ '[...document.querySelectorAll("[role=dialog] button")].some(b => b.textContent === "Choose" && !b.disabled)'
ask '[...document.querySelectorAll("[role=dialog] button")].find(b => b.textContent === "Choose").click(); return true' >/dev/null
echo "opens the added project's page, its composer starting in it"
until_ 'document.querySelector("[data-slot=project-overview]")?.textContent.includes("orchard")'

echo "finds a project with command-K from the machine's page"
ask 'location.hash = "#/new"; return true' >/dev/null
until_ 'document.querySelector("[data-slot=machine-page]")'
ask "key:cmd+k" >/dev/null
until_ 'document.activeElement?.closest("[role=dialog]")'
ask 'const e = document.activeElement; Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(e, "orch"); e.dispatchEvent(new Event("input", {bubbles: true})); return true' >/dev/null
until_ '[...document.querySelectorAll("[role=dialog] [data-slot=command-item]")].some(i => i.textContent.includes("orchard"))'
ask '[...document.querySelectorAll("[role=dialog] [data-slot=command-item]")].find(i => i.textContent.includes("orchard")).click(); return true' >/dev/null
until_ 'document.querySelector("[data-slot=project-overview]")?.textContent.includes("orchard")'

echo "runs a conversation"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "plant apple trees"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
until_ 'document.querySelectorAll("main *").length && [...document.querySelectorAll("main p")].some(p => p.textContent.includes("plant apple trees"))'
sleep 2
ask snapshot conversation >/dev/null

echo "opens what the conversation used"
until_ 'document.querySelector("[data-slot=usage-meter-breakdown]")'
ask 'document.querySelector("[data-slot=usage-meter-breakdown]").click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[data-slot=usage-meter-row]")].some(r => r.innerText.includes("Requests"))'
ask snapshot usage >/dev/null
ask 'document.querySelector("[data-slot=usage-meter-breakdown]").click(); return true' >/dev/null
until_ '!document.querySelector("[data-slot=usage-meter-rows]")'

echo "opens what a turn used"
ask '[...document.querySelectorAll("main [data-slot=agent-turn-info-trigger]")].at(-1).click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[data-slot=agent-turn-detail]")].some(d => d.textContent.includes("Output"))'
ask snapshot turn >/dev/null
ask '[...document.querySelectorAll("main [data-slot=agent-turn-info-trigger]")].at(-1).click(); return true' >/dev/null
until_ '!document.querySelector("[data-slot=agent-turn-details]")'

echo "attaches files to a message"
ask 'const c = document.createElement("canvas"); c.width = 64; c.height = 64; const g = c.getContext("2d"); g.fillStyle = "#3a7"; g.fillRect(0, 0, 64, 64); const png = await new Promise((r) => c.toBlob(r, "image/png")); const d = new DataTransfer(); d.items.add(new File(["rows of trees"], "notes.txt", {type: "text/plain"})); d.items.add(new File([png], "orchard.png", {type: "image/png"})); const i = document.querySelector("main input[type=file]"); i.files = d.files; i.dispatchEvent(new Event("change", {bubbles: true})); return true' >/dev/null
# Files picked at the caret are chips in the editable message.
until_ '[...document.querySelectorAll("[contenteditable=true] [data-slot=composer-chip][data-kind=attachment]")].length === 2 && !document.querySelector("[contenteditable=true] [data-state=uploading]")'
ask snapshot attachments >/dev/null
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("selectAll"); document.execCommand("delete"); return true' >/dev/null
until_ '!document.querySelector("[contenteditable=true] [data-slot=composer-chip][data-kind=attachment]")'

echo "tells of a turn that ended while the reader was elsewhere"
conversation=$(ask 'return location.hash' | sed 's/^ok //')
# Each turn that ends unseen is told of; the window of a test is never
# the key one, so this counts the first conversation's turn too.
before=$(ask notices | grep -o '"body"' | wc -l)
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "water the apple trees every morning"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); location.hash = "#/usage"; return true' >/dev/null
i=0
until [ "$(ask notices | grep -o '"body"' | wc -l)" -gt "$before" ]; do
  i=$((i + 1)); [ $i -gt 100 ] && { echo "no notice: $(ask notices)" >&2; exit 1; }; sleep 0.2
done
# Keys come sorted: body, target, title.
ask notices | grep -q "\"body\":\"Finished\",\"target\":\"#\\\\/c\\\\/${conversation##*/}\"" ||
  { echo "notice: $(ask notices)" >&2; exit 1; }
# Notices open only the app's own conversations.
r=$(ask 'try { await window.webkit.messageHandlers.vandra.postMessage({kind: "notify", title: "x", body: "y", target: "javascript:alert(1)"}); return "taken" } catch (e) { return "refused" }')
[ "$r" = "ok refused" ] || { echo "a bad target was $r" >&2; exit 1; }
r=$(ask 'try { await window.webkit.messageHandlers.vandra.postMessage({kind: "notify", title: "x", body: "y", target: "#/n/0123456789ab/c/abcdefghijklmnopqrstuvwxyz"}); return "taken" } catch (e) { return "refused" }')
[ "$r" = "ok taken" ] || { echo "another Node's conversation was $r" >&2; exit 1; }
# The usage page charts what each day cost.
until_ 'document.querySelector("main [data-slot=chart] .recharts-bar-rectangle path")'
sleep 1
ask snapshot usage-page >/dev/null
ask "location.hash = \"$conversation\"; return true" >/dev/null

echo "finds a conversation by what was said in it"
ask 'location.hash = "#/search/EVERY morning"; return true' >/dev/null
until_ '[...document.querySelectorAll("main mark")].some(m => m.textContent === "every morning")'
ask snapshot search >/dev/null
ask 'document.querySelector("main [role=listitem] a").click(); return true' >/dev/null
until_ "location.hash === \"$conversation\""

echo "folds the project of the open conversation, its menu opening its page"
fold='[...document.querySelectorAll("[data-slot=project-row] > button")].find(b => b.textContent.includes("orchard"))'
until_ "($fold)?.getAttribute(\"aria-expanded\") === \"true\""
ask "($fold).click(); return true" >/dev/null
# Closed by the reader, it stays closed while they stay.
until_ "($fold).getAttribute(\"aria-expanded\") === \"false\""
sleep 1
ask "return ($fold).getAttribute(\"aria-expanded\")" | grep -qx "ok false" || { echo "the project opened again by itself" >&2; exit 1; }
ask 'document.querySelector("[data-slot=project-row] [aria-label^=\"More for orchard\"]").click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[role=menuitem]")].some(i => i.textContent === "Open project")'
ask '[...document.querySelectorAll("[role=menuitem]")].find(i => i.textContent === "Open project").click(); return true' >/dev/null
# Arriving at its page opens it.
until_ "document.querySelector(\"[data-slot=project-overview]\")?.textContent.includes(\"orchard\") && ($fold).getAttribute(\"aria-expanded\") === \"true\""
ask "location.hash = \"$conversation\"; return true" >/dev/null
until_ '[...document.querySelectorAll("main p")].some(p => p.textContent.includes("every morning"))'

echo "forks a conversation from a turn"
ask 'document.querySelector("main [data-slot=agent-turn-more]").click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[role=menuitem]")].some(i => i.textContent.includes("Fork from here"))'
ask '[...document.querySelectorAll("[role=menuitem]")].find(i => i.textContent.includes("Fork from here")).click(); return true' >/dev/null
# The copy shows the first turn alone, and goes on from it.
until_ "location.hash !== \"$conversation\" && [...document.querySelectorAll(\"main p\")].some(p => p.textContent.includes(\"plant apple trees\")) && !document.querySelector(\"main\").innerText.includes(\"every morning\")"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "graft a pear branch"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
until_ '[...document.querySelectorAll("main p")].some(p => p.textContent.includes("You said: graft a pear branch")) && !document.querySelector("main").innerText.includes("every morning")'
ask snapshot fork >/dev/null
ask "location.hash = \"$conversation\"; return true" >/dev/null
until_ '[...document.querySelectorAll("main p")].some(p => p.textContent.includes("every morning")) && !document.querySelector("main").innerText.includes("graft a pear branch")'

echo "shows the agent's plan"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "plan water the trees, prune them, pick the apples"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[data-slot=todo-list]")].some(l => l.textContent.includes("prune them") && l.textContent.includes("1 of 3"))'
sleep 1
ask snapshot plan >/dev/null

echo "shows what a subagent handed back"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "delegate the roots"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
until_ '[...document.querySelectorAll("main p")].some(p => p.textContent.includes("You said: delegate the roots"))'
# Opens the turn's closed parts, one a try, down to the subagent's report.
until_ '(() => { const t = [...document.querySelectorAll("main [data-slot=agent-turn]")].at(-1); t.querySelector("[aria-expanded=false]")?.click(); return [...t.querySelectorAll("[data-slot=agent-turn-result]")].some(r => r.textContent.includes("Looked into the roots")); })()'
sleep 1
ask snapshot subagent >/dev/null

echo "asks before the agent runs a command"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "ask touch ladder"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
# The card stands in the composer's place; the conversation says it waits.
until_ '[...document.querySelectorAll("[data-slot=composer-takeover-request] [data-slot=agent-request-footer] button")].some(b => b.innerText === "Allow") && document.querySelector("main [data-slot=agent-request][data-waiting]")'
sleep 1
ask snapshot request >/dev/null
ask '[...document.querySelectorAll("[data-slot=agent-request-footer] button")].find(b => b.innerText === "Allow").click(); return true' >/dev/null
until_ '!document.querySelector("[data-slot=agent-request]") && [...document.querySelectorAll("main p")].some(p => p.textContent.includes("You said: ask touch ladder"))'

echo "lets the reader decline the agent's questions"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "questions"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
until_ 'document.querySelector("[data-slot=questionnaire-decline]")'
sleep 1
ask snapshot questions >/dev/null
ask 'document.querySelector("[data-slot=questionnaire-decline]").click(); return true' >/dev/null
until_ '!document.querySelector("[data-slot=agent-request]") && [...document.querySelectorAll("main p")].some(p => p.textContent.includes("Declined."))'

echo "says why a turn failed"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "fail"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
until_ '/Turn failed.*fake agent failed as asked/.test(document.querySelector("main [data-slot=message-error]")?.textContent ?? "")'
# The agent failed before recording the message; it still shows, once.
until_ '[...document.querySelectorAll("main [data-slot=user-message-text]")].filter(t => t.textContent.trim() === "fail").length === 1'
sleep 1
ask snapshot failed >/dev/null

echo "shows a picture a tool gave back, to copy or open"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "shot"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
# Images load as they come near the screen: bring the gallery there.
until_ '(document.querySelector("main [data-slot=media-gallery]")?.scrollIntoView({block: "center"}), [...document.querySelectorAll("main [data-slot=media-gallery] img")].some(i => i.complete && i.naturalWidth > 0))'
until_ 'document.querySelector("main [data-slot=media-gallery] button[aria-label=\"Copy image\"]") && document.querySelector("main [data-slot=media-gallery] [aria-label=\"Open in new tab\"]")'
sleep 1
ask snapshot image >/dev/null

echo "suggests the agent's commands after a slash"
type_in() { ask "const e = document.querySelector(\"[contenteditable=true]\"); e.focus(); document.execCommand(\"insertText\", false, \"$1\"); return true" >/dev/null; }
clear_in() { ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("selectAll"); document.execCommand("delete"); return true' >/dev/null; }
type_in /har
until_ '[...document.querySelectorAll("[data-slot=composer-suggestions] [role=option]")].some(o => o.textContent.includes("harvest") && o.textContent.includes("Harvest what is ripe"))'
ask snapshot commands >/dev/null
ask '[...document.querySelectorAll("[data-slot=composer-suggestions] [role=option]")].find(o => o.textContent.includes("harvest")).click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[data-slot=composer-chip][data-kind=mention]")].some(c => c.textContent.includes("harvest"))'
clear_in

echo "suggests files after an at sign"
type_in @plan
until_ '[...document.querySelectorAll("[data-slot=composer-suggestions] [role=option]")].some(o => o.textContent.includes("rows/planting-plan.md"))'
ask snapshot files >/dev/null
ask '[...document.querySelectorAll("[data-slot=composer-suggestions] [role=option]")].find(o => o.textContent.includes("planting-plan.md")).click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[data-slot=composer-chip][data-kind=mention]")].some(c => c.textContent.includes("rows/planting-plan.md"))'
clear_in

echo "compacts the conversation on request"
ask 'document.querySelector("button[data-slot=usage-meter-breakdown]").click(); return true' >/dev/null
until_ 'document.querySelector("[data-slot=usage-meter-actions] button:not([disabled])")?.textContent.startsWith("Compact")'
ask 'document.querySelector("[data-slot=usage-meter-actions] button").click(); return true' >/dev/null
# The popover closes as the compaction starts.
until_ '!document.querySelector("[data-slot=usage-meter-actions]")'
# textContent: the picture above was scrolled into view, so the reader is
# off the end and the new notice is not rendered, with no innerText.
until_ '[...document.querySelectorAll("main [data-slot=message-divider]")].some(d => d.textContent.includes("Conversation summarized"))'
until_ 'document.querySelector("button[aria-label=\"Send\"]") && !document.querySelector("button[aria-label=\"Stop\"]")'

echo "runs a turn while follow-up messages are queued"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "wait"); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Send\"]:not([disabled])")'
ask 'document.querySelector("button[aria-label=\"Send\"]").click(); return true' >/dev/null
until_ 'document.querySelector("button[aria-label=\"Stop\"]")'
# Before the agent shows anything, the turn says it works, and for how long.
# textContent, as what is scrolled out of view is not rendered and has no
# innerText.
until_ '/[1-9]s/.test(document.querySelector("main [data-slot=agent-turn-elapsed]")?.textContent ?? "")'
ask snapshot running >/dev/null

echo "queues messages during a turn, to reorder or put back to edit"
queued='[...document.querySelectorAll("[data-slot=composer-queue-item]")].map(i => i.textContent)'
for m in "water the rows" "fetch the ladder"; do
	ask "const e = document.querySelector(\"[contenteditable=true]\"); e.focus(); document.execCommand(\"insertText\", false, \"$m\"); return true" >/dev/null
	until_ "$(text "$m")"
	ask 'document.querySelector("[contenteditable=true]").dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", code: "Enter", bubbles: true, cancelable: true})); return true' >/dev/null
	until_ "$queued.some(t => t.includes(\"$m\"))"
done
ask 'document.querySelector("button[aria-label=\"Move message 1\"]").dispatchEvent(new KeyboardEvent("keydown", {key: "ArrowDown", code: "ArrowDown", altKey: true, bubbles: true, cancelable: true})); return true' >/dev/null
until_ "(q => q.length === 2 && q[0].includes(\"fetch the ladder\") && q[1].includes(\"water the rows\"))($queued)"
ask snapshot queue >/dev/null
ask '[...document.querySelectorAll("[data-slot=composer-queue-item]")].find(i => i.textContent.includes("water the rows")).querySelector("button[aria-label=\"Edit\"]").click(); return true' >/dev/null
until_ "(q => q.length === 1 && q[0].includes(\"fetch the ladder\"))($queued) && document.querySelector(\"[contenteditable=true]\").textContent.includes(\"water the rows\")"
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("selectAll"); document.execCommand("delete"); return true' >/dev/null
ask '[...document.querySelectorAll("[data-slot=composer-queue-item]")].find(i => i.textContent.includes("fetch the ladder")).querySelector("button[aria-label=\"Remove\"]").click(); return true' >/dev/null
until_ '!document.querySelector("[data-slot=composer-queue-item]")'
ask 'const e = document.querySelector("[contenteditable=true]"); e.focus(); document.execCommand("insertText", false, "pick the apples now"); return true' >/dev/null
until_ "$(text "pick the apples now")"
ask 'document.querySelector("[contenteditable=true]").dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", code: "Enter", metaKey: true, bubbles: true, cancelable: true})); return true' >/dev/null
# The fake agent cannot take steering; the message waits first in its queue.
until_ "$queued.some(t => t.includes(\"pick the apples now\"))"
ask 'document.querySelector("button[aria-label=\"Stop\"]").click(); return true' >/dev/null
until_ 'document.querySelector("[data-slot=composer-queue-item] button[aria-label=\"Send now\"]")'
ask 'document.querySelector("[data-slot=composer-queue-item] button[aria-label=\"Send now\"]").click(); return true' >/dev/null
until_ '[...document.querySelectorAll("main p")].some(p => p.textContent.includes("You said: pick the apples now"))'
# The stopped turn had shown nothing, and still says it was stopped.
until_ '[...document.querySelectorAll("main [data-slot=agent-turn-info]")].some(i => i.textContent.includes("Stopped by you"))'

echo "lists its devices, invites one and lets it in after comparing codes"
ask 'location.hash = "#/devices"; return true' >/dev/null
until_ '[...document.querySelectorAll("main [role=listitem]")].some(row => row.textContent.includes("This device") && row.textContent.includes("Online"))'
[ "$(ask 'return document.querySelectorAll("main [role=listitem]").length')" = "ok 1" ] || { echo "more than the app device" >&2; exit 1; }
ask 'location.hash = "#/devices/pair"; return true' >/dev/null
choose_address() {
  until_ 'document.querySelector("main [aria-label=Address]")'
  ask 'document.querySelector("main [aria-label=Address]").click(); return true' >/dev/null
  until_ "[...document.querySelectorAll(\"[role=option]\")].some(o => o.textContent.trim() === \"$1\")"
  ask "[...document.querySelectorAll(\"[role=option]\")].find(o => o.textContent.trim() === \"$1\").click(); return true" >/dev/null
}
close_invite() {
  ask 'location.hash = "#/devices"; return true' >/dev/null
  until_ 'location.hash === "#/devices" && document.querySelector("a[href=\"#/devices/https\"]") && !document.querySelector("main a[aria-label=\"Invite link\"]")'
}
choose_address 127.0.0.1
until_ 'document.querySelector("main a[aria-label=\"Invite link\"]")?.href.startsWith("http://127.0.0.1:7985/#/networks/")'
link=$(ask 'return document.querySelector("main a[aria-label=\"Invite link\"]").href' | sed 's/^ok //')
ask snapshot devices >/dev/null
go build -o "$work/pair-dial" ./test/pair-dial
"$work/pair-dial" "$link" >"$work/pair.out" 2>&1 &
dial=$!
until_ 'document.querySelector("[role=img][aria-label^=\"Pairing code\"]")'
i=0
until grep -q '^code ' "$work/pair.out"; do
  i=$((i + 1)); [ $i -gt 300 ] && { echo "no pairing code" >&2; cat "$work/pair.out" >&2; exit 1; }; sleep 0.1
done
code=$(sed -n 's/^code //p' "$work/pair.out")
shown=$(ask 'return document.querySelector("[role=img][aria-label^=\"Pairing code\"]").textContent.replace(" ", "")' | sed 's/^ok //')
[ "$shown" = "$code" ] || { echo "app shows $shown, device $code" >&2; exit 1; }
ask snapshot pairing >/dev/null
ask '[...document.querySelectorAll("[role=dialog] button")].find(b => b.textContent === "Allow").click(); return true' >/dev/null
wait "$dial" || { echo "pairing not allowed" >&2; cat "$work/pair.out" >&2; exit 1; }
dial=""
devices=$(bin/VandraTest.app/Contents/Helpers/vandra devices --dir "$work/state")
printf '%s\n' "$devices" | awk '$2 == "device" && $3 == "pair-dial" && $4 ~ /^[0-9]{4}-/ {found++} END {exit found != 1}' ||
  { echo "expected pair-dial device name: $devices" >&2; exit 1; }
printf '%s\n' "$devices" | awk '$2 == "app" && $3 == "Vandra" && $4 == "app" && $5 ~ /^[0-9]{4}-/ {found++} END {exit found != 1}' ||
  { echo "expected Vandra app device name: $devices" >&2; exit 1; }
[ -f "$work/state/roster.json" ] && [ -f "$work/state/seen.json" ] && [ ! -e "$work/state/devices.json" ] ||
  { echo "expected roster and seen state without devices.json" >&2; exit 1; }
paired=$(bin/VandraTest.app/Contents/Helpers/vandra devices --dir "$work/state" | wc -l | tr -d ' ')
until_ '!document.querySelector("[role=img][aria-label^=\"Pairing code\"]") && location.hash === "#/devices/pair"'
close_invite
until_ 'document.querySelectorAll("main [role=listitem]").length === 2'
echo "serves other devices over HTTPS, and invites them there"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 -subj /CN=vandra.test \
  -addext "subjectAltName=DNS:vandra.test" -keyout "$work/key.pem" -out "$work/cert.pem" >/dev/null 2>&1
fill() { ask "const e = document.querySelector(\"$1\"); Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, \"value\").set.call(e, \"$2\"); e.dispatchEvent(new Event(\"input\", {bubbles: true})); return true" >/dev/null; }
until_ 'document.querySelector("a[href=\"#/devices/https\"] [role=status]")?.textContent === "Off"'
ask 'document.querySelector("a[href=\"#/devices/https\"]").click(); return true' >/dev/null
until_ 'document.querySelector("main #https-port")'
fill "#https-port" 7986
fill "#https-certFile" "$work/cert.pem"
fill "#https-keyFile" "$work/key.pem"
ask '[...document.querySelectorAll("main button")].find(b => b.textContent === "Turn on").click(); return true' >/dev/null
until_ 'document.querySelector("a[href=\"#/devices/https\"] [role=status]")?.textContent === "vandra.test:7986" && location.hash === "#/devices"'
curl -sk --resolve vandra.test:7986:127.0.0.1 https://vandra.test:7986/ | grep -q '<div id="root">' || { echo "not served over HTTPS" >&2; exit 1; }
ask 'location.hash = "#/devices/pair"; return true' >/dev/null
until_ 'document.querySelector("main a[aria-label=\"Invite link\"]")?.href.startsWith("https://vandra.test:7986/#/networks/") && document.querySelector("main [data-slot=qr-code]")'
ask snapshot https >/dev/null
close_invite
ask 'document.querySelector("a[href=\"#/devices/https\"]").click(); return true' >/dev/null
until_ 'document.querySelector("main #https-port")'
ask '[...document.querySelectorAll("main button")].find(b => b.textContent === "Turn off").click(); return true' >/dev/null
until_ 'document.querySelector("a[href=\"#/devices/https\"] [role=status]")?.textContent === "Off" && location.hash === "#/devices"'
! curl -sk --max-time 2 --resolve vandra.test:7986:127.0.0.1 https://vandra.test:7986/ >/dev/null 2>&1 || { echo "still served over HTTPS" >&2; exit 1; }
echo "serves its local network over plain HTTP by default, and pairs a device there"
until_ 'document.querySelector("a[href=\"#/devices/lan\"]")'
ask 'document.querySelector("a[href=\"#/devices/lan\"]").click(); return true' >/dev/null
until_ 'document.querySelector("#lan-urls a")'
lanlink='[...document.querySelectorAll("#lan-urls a")].map(a => a.href).find(h => /^http:\/\/(10|192\.168|172\.(1[6-9]|2\d|3[01]))\.[\d.]+:7985\/$/.test(h))'
until_ "$lanlink"
lan=$(ask "return $lanlink" | sed 's/^ok //')
curl -s --max-time 5 "$lan" | grep -q '<div id="root">' || { echo "not served at $lan" >&2; exit 1; }
# The Mac's own name comes first, which stays the same when its address changes.
name="http://$(scutil --get LocalHostName | tr A-Z a-z).local:7985/"
until_ "document.querySelector(\"#lan-urls a\")?.href === \"$name\""
ask 'location.hash = "#/devices/pair"; return true' >/dev/null
# Select the LAN address instead of the preferred .local name.
choose_address "$(ask "return new URL(\"$lan\").hostname" | sed 's/^ok //')"
until_ "document.querySelector(\"main a[aria-label='Invite link']\")?.href.startsWith(\"$lan#/networks/\")"
link=$(ask 'return document.querySelector("main a[aria-label=\"Invite link\"]").href' | sed 's/^ok //')
"$work/pair-dial" "$link" >"$work/pair.out" 2>&1 &
dial=$!
until_ 'document.querySelector("[role=img][aria-label^=\"Pairing code\"]")'
ask '[...document.querySelectorAll("[role=dialog] button")].find(b => b.textContent === "Allow").click(); return true' >/dev/null
wait "$dial" || { echo "pairing over the local network failed" >&2; cat "$work/pair.out" >&2; exit 1; }
dial=""
paired=$(bin/VandraTest.app/Contents/Helpers/vandra devices --dir "$work/state" | wc -l | tr -d ' ')
ask snapshot lan >/dev/null
until_ '!document.querySelector("[role=img][aria-label^=\"Pairing code\"]")'
close_invite
ask 'location.hash = "#/devices/lan"; return true' >/dev/null
lan_switch="document.querySelector(\"[role=switch][aria-label='Local network']\")"
until_ "$lan_switch"
ask "$lan_switch.click(); return true" >/dev/null
until_ "$lan_switch?.getAttribute('aria-checked') === 'false'"
! curl -s --max-time 2 "$lan" >/dev/null 2>&1 || { echo "still served at $lan" >&2; exit 1; }

echo "hands links to the page, which offers a relay without adding it"
# Given to the running test app; should open start another, it keeps to
# the test's own Node.
open_link() {
  open -g -a "$PWD/bin/VandraTest.app" --env VANDRA_DIR="$work/state" --env VANDRA_SCRATCH="$work/scratch" --env VANDRA_LOGS="$work/logs" \
    --env VANDRA_LISTEN=127.0.0.1:7985 --env VANDRA_AGENTS=fake "$1" 2>/dev/null
}
ask 'location.hash = "#/devices"; return true' >/dev/null
# A malformed link goes home; one of a kind a newer Vandra knows says so.
open_link "vandra://relays/Relay.example.test"
until_ 'location.hash === "#/"'
open_link "vandra://planets/relay.example.test"
until_ '[...document.querySelectorAll("[role=alertdialog]")].some(d => d.textContent.includes("needs a newer Vandra"))'
ask '[...document.querySelectorAll("[role=alertdialog] button")].find(b => b.textContent === "Cancel").click(); return true' >/dev/null
until_ 'location.hash === "#/" && !document.querySelector("[role=alertdialog]")'
open_link "vandra://relays/relay.example.test"
until_ 'document.querySelector("main input[aria-label=\"Relay URL\"]")?.value === "wss://relay.example.test/"'
sleep 1
[ "$(ask 'return [...document.querySelectorAll("main li")].some(l => l.textContent.includes("relay.example.test"))')" = "ok 0" ] ||
  { echo "the link added the relay" >&2; exit 1; }
! grep -rqs relay.example.test "$work/state" || { echo "the link saved the relay" >&2; exit 1; }
[ "$(pgrep -f "VandraTest.app/Contents/MacOS/Vandra" | wc -l | tr -d ' ')" = 1 ] || { echo "the link started another app" >&2; exit 1; }
ask snapshot relay-link >/dev/null
ask "location.hash = \"$conversation\"; return true" >/dev/null

echo "restarts the Node after a crash and reconnects"
old=$(node_pid)
kill -9 "$old"
i=0
while new=$(node_pid); [ -z "$new" ] || [ "$new" = "$old" ]; do
  i=$((i + 1)); [ $i -gt 100 ] && { echo "Node not restarted" >&2; exit 1; }; sleep 0.1
done
until_ "!$(text "Reconnecting")"

echo "follows the dark appearance"
ask "appearance:dark" >/dev/null
sleep 0.5
ask snapshot dark >/dev/null
ask "size:390x780" >/dev/null
sleep 0.5
ask snapshot phone >/dev/null

echo "keeps a tool's picture within a phone's width"
ask 'const g = document.querySelector("main [data-slot=media-gallery]"); g.scrollIntoView({block: "center"}); return true' >/dev/null
sleep 0.5
until_ '(() => { const g = document.querySelector("main [data-slot=media-gallery]"); const c = g.closest("[data-slot=message]") ?? g.parentElement; return g.getBoundingClientRect().right <= c.getBoundingClientRect().right + 0.5; })()'
ask snapshot phone-image >/dev/null

echo "folds the composer's settings behind its options on a phone"
until_ 'document.querySelector("main [data-slot=composer-options]")?.checkVisibility() && ![...document.querySelectorAll("main button[aria-label^=\"Permissions: \"]")].some(b => b.checkVisibility())'
ask 'document.querySelector("main [data-slot=composer-options]").click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[data-slot=composer-options-item]")].some(r => r.textContent.startsWith("Permissions"))'
ask snapshot options >/dev/null
ask '[...document.querySelectorAll("[data-slot=composer-options-item]")].find(r => r.textContent.startsWith("Permissions")).click(); return true' >/dev/null
until_ '[...document.querySelectorAll("[role=option], [role=menuitemradio]")].some(o => o.checkVisibility())'
ask snapshot options-permissions >/dev/null

echo "stops its Node when killed, idle"
# Left alone, the main run loop sleeps: the kill must wake it.
sleep 3
kill "$pid"
i=0
while kill -0 "$pid" 2>/dev/null; do
  i=$((i + 1)); [ $i -gt 100 ] && { echo "idle app ignored a kill" >&2; exit 1; }; sleep 0.1
done
wait "$pid" || true
pid=""
sleep 1
[ -z "$(node_pid)" ] || { echo "Node left running" >&2; exit 1; }

echo "opens again as the same device"
VANDRA_DIR="$work/state" VANDRA_SCRATCH="$work/scratch" VANDRA_LOGS="$work/logs" VANDRA_LISTEN=127.0.0.1:7985 VANDRA_AGENTS=fake \
  VANDRA_AUTOMATION="$work/auto" "$app" >"$work/app.out" 2>&1 &
pid=$!
i=0
until current_key=$(bin/VandraTest.app/Contents/Helpers/vandra devices --dir "$work/state" 2>/dev/null | awk '$2 == "app" {print $1}') && [ -n "$current_key" ]; do
  i=$((i + 1)); [ $i -gt 200 ] && { echo "no app device after reopening" >&2; exit 1; }; sleep 0.1
done
[ "$current_key" = "$app_key" ] || { echo "app device changed after reopening" >&2; exit 1; }
[ "$(bin/VandraTest.app/Contents/Helpers/vandra devices --dir "$work/state" | wc -l | tr -d ' ')" = "$paired" ] || { echo "app paired with an invite" >&2; exit 1; }
until_ "$(text "Add project")"
ask "size:1280x820" >/dev/null
until_ "$(text orchard)"
current_key=$(bin/VandraTest.app/Contents/Helpers/vandra devices --dir "$work/state" | awk '$2 == "app" {print $1}')
[ "$current_key" = "$app_key" ] || { echo "app device changed after connecting" >&2; exit 1; }
[ "$(shasum -a 256 "$work/state/app-device.json" | awk '{print $1}')" = "$app_key_file" ] || { echo "app key file changed after reopening" >&2; exit 1; }
[ "$(bin/VandraTest.app/Contents/Helpers/vandra devices --dir "$work/state" | wc -l | tr -d ' ')" = "$paired" ] || { echo "app paired with an invite" >&2; exit 1; }

echo "joins another Network from an invite link, after a refused try goes back to its own"
vandra=bin/VandraTest.app/Contents/Helpers/vandra
"$vandra" node --dir "$work/other" --listen 127.0.0.1:7986 --agents fake --log "$work/other.log" >/dev/null 2>&1 &
other=$!
i=0
until "$vandra" pair --dir "$work/other" >/dev/null 2>&1; do
  i=$((i + 1)); [ $i -gt 100 ] && { echo "the other Node did not start" >&2; exit 1; }; sleep 0.2
done
network() { sed -n 's/.*"network": *"\([^"]*\)".*/\1/p' "$1/identity.json"; }
own=$(network "$work/state")
# invite is the other Node's invite as a vandra:// link: its twin, unwrapped.
invite() {
  twin=$("$vandra" pair --dir "$work/other" | awk '$1 ~ /^http:\/\/127\.0\.0\.1:7986\// {print $1; exit}')
  rest=${twin#*#/}
  printf 'vandra://%s#%s' "${rest%%\?*}" "${rest#*\?}"
}
# rejoin opens an invite in the app, chooses to join, and answers the code
# on the other Node with $1.
rejoin() {
  open_link "$(invite)"
  until_ '[...document.querySelectorAll("[role=alertdialog]")].some(d => d.textContent.includes("Join this network?"))'
  ask '[...document.querySelectorAll("[role=alertdialog] button")].find(b => b.textContent === "Join").click(); return true' >/dev/null
  until_ 'document.querySelector("[role=img][aria-label^=\"Pairing code\"]")?.textContent.trim()'
  code=$(ask 'return document.querySelector("[role=img][aria-label^=\"Pairing code\"]").textContent.replace(/\s/g, "")' | sed 's/^ok //')
  "$vandra" pair "$1" --dir "$work/other" "$code" >/dev/null || { echo "could not $1 the code" >&2; exit 1; }
}
# workspace waits for the workspace after the first launch's page, past
# the devices that page then offers.
workspace() {
  until_ "$(text "Add project") || $(text "Later")"
  if [ "$(ask "return $(text "Later")")" = "ok 1" ]; then
    ask '[...document.querySelectorAll("button")].find(b => b.textContent === "Later").click(); return true' >/dev/null
  fi
  until_ "$(text "Add project")"
}
rejoin deny
until_ "$(text "Go back to this Mac's network")"
ask snapshot rejoin-refused >/dev/null
ask '[...document.querySelectorAll("button")].find(b => b.textContent.startsWith("Go back to this Mac")).click(); return true' >/dev/null
workspace
[ "$(network "$work/state")" = "$own" ] || { echo "a refused join changed the Network" >&2; exit 1; }
rejoin allow
workspace
[ "$(network "$work/state")" = "$(network "$work/other")" ] || { echo "the app did not join the other Network" >&2; exit 1; }
ask snapshot rejoined >/dev/null
kill "$other"
wait "$other" || true
other=""

kill "$pid"
wait "$pid" || true
pid=""

echo "relaunches a signed replacement while it says the Node could not start"
mkdir -p "$work/broken"
printf 'not json\n' >"$work/broken/identity.json"
VANDRA_DIR="$work/broken" VANDRA_LOGS="$work/broken-logs" VANDRA_LISTEN=127.0.0.1:7985 VANDRA_AGENTS=fake \
  "$app" >"$work/app.out" 2>&1 &
pid=$!
i=0
until [ -s "$work/broken-logs/node.err" ]; do
  i=$((i + 1)); [ $i -gt 100 ] && { echo "the broken Node did not fail" >&2; exit 1; }; sleep 0.1
done
# The third startup failure opens a modal alert after retries at 1 and 2 seconds.
sleep 5
mv "$work/broken-logs/node.err" "$work/broken-logs/previous.err"
ditto bin/VandraTest.app "$work/new.app"
mv bin/VandraTest.app "$work/old.app"
mv "$work/new.app" bin/VandraTest.app
i=0
while kill -0 "$pid" 2>/dev/null; do
  i=$((i + 1)); [ $i -gt 200 ] && { echo "old app stayed alive after replacement" >&2; exit 1; }; sleep 0.1
done
wait "$pid" || true
pid=""
i=0
until [ -n "$pid" ] && [ -s "$work/broken-logs/node.err" ]; do
  pid=$(ps -axww -o pid=,command= | awk -v app="$(pwd -P)/$app" '
    { pid=$1; sub(/^[[:space:]]*[0-9]+[[:space:]]+/, "") }
    $0 == app || index($0, app " ") == 1 { print pid }
  ')
  i=$((i + 1)); [ $i -gt 200 ] && { echo "replacement did not start with the previous settings" >&2; exit 1; }; sleep 0.1
done

echo "quits on a kill while it says the Node could not start"
sleep 5
kill "$pid"
i=0
while kill -0 "$pid" 2>/dev/null; do
  i=$((i + 1)); [ $i -gt 50 ] && { echo "app ignored a kill while its alert was up" >&2; exit 1; }; sleep 0.1
done
pid=""
echo "ok; snapshots in $out"
