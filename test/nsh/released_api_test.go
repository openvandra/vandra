package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/openvandra/vandra/internal/apppb"
)

// nsh is installed apart from the Node, so it meets Nodes already released:
// a name one of them does not serve fails only when a person presses the
// button. testdata/released-api holds what each release's api.proto
// declares, a kind and a name to a line, * ending a prefix.

const senders = `query|command|commandResult|openChannel|send|mirror|log|follow|feed|writeBlob|openBlob|CollectionStore`

var (
	apiRefRe = regexp.MustCompile(`\bAPI\.([A-Za-z]+)`)
	sendRe   = regexp.MustCompile(`(\.|\.#)?\b(` + senders + `)\s*(?:\?\.\s*)?[(<]`)
	aliasRe  = regexp.MustCompile(`(?m)\b(?:const|let|var)\s+\w+\s*=\s*(?:\w+\.)+(` + senders + `)\s*(?:;|$)`)
	defineRe = regexp.MustCompile(`(?:function|async|get|set)\s+#?$`)
	// A definition's first parameter says its type.
	parameterRe = regexp.MustCompile(`^[A-Za-z]+\??: `)
	stringRe    = regexp.MustCompile(`^(?:"([^"\\]*)"|'([^'\\]*)')$`)
	prefixRe    = regexp.MustCompile("^`([a-z-]+/)\\$\\{")
	constRe     = regexp.MustCompile("(?s)\\bconst ([A-Za-z_]+) = (?:\\([^)]*\\) =>\\s*)?(\"[^\"]*\"|'[^']*'|`[^`]*`);")
	callRe      = regexp.MustCompile(`^([A-Za-z]+)\([^()]*\)$`)
	quotedRe    = regexp.MustCompile(`"([A-Za-z]+\.[A-Za-z]+)"`)
	// Strings are matched first, so that a // within one is kept.
	commentRe = regexp.MustCompile("(?s)\"(?:[^\"\\\\\\n]|\\\\.)*\"|'(?:[^'\\\\\\n]|\\\\.)*'|`(?:[^`\\\\]|\\\\.)*`|//[^\\n]*|/\\*.*?\\*/")
	// These send payloads on a channel or socket, not method names to a Node.
	payloadRe = regexp.MustCompile(`\b(ch|channel|view|super)!?\s*$`)
)

// passed are the senders handed a name by their callers, which are read
// themselves. A new one is added here once its callers are known to be read.
var passed = map[string]bool{
	"packages/app/src/api.ts query name":                                                           true,
	"packages/app/src/api.ts commandResult name":                                                   true,
	"packages/app/src/agents.ts command name":                                                      true,
	"packages/app/src/command.ts command name":                                                     true,
	"packages/app/src/index.ts command declared(m).name":                                           true,
	"packages/app/src/live.ts log name":                                                            true,
	"apps/nsh/src/client/blackhole-remote.ts command name":                                         true,
	"apps/nsh/src/client/blackhole-remote.ts query name":                                           true,
	"apps/nsh/src/client/settings-mirrors.ts mirror collection":                                    true,
	"apps/nsh/src/client/collection-store.ts mirror collection":                                    true,
	"apps/nsh/src/client/decoding.ts mirror collection":                                            true,
	"apps/nsh/src/client/decoding.ts follow collection":                                            true,
	"apps/nsh/src/client/exits.ts mirror collection":                                               true,
	"apps/nsh/src/client/node-store.ts CollectionStore collection":                                 true,
	"apps/nsh/src/client/sharing.ts mirror name":                                                   true,
	"apps/nsh/src/client/guest.ts log `${namespace}/transcript`":                                   true,
	"apps/nsh/src/client/guest.ts mirror `${namespace}/${name}`":                                   true,
	"apps/nsh/src/client/network-settings.ts mirror collections[page as keyof typeof collections]": true,
	"apps/nsh/src/shared/guestModel.ts command name":                                               true,
	"apps/nsh/src/shared/guestModel.ts query name":                                                 true,
	// These ask no Node by name: a list's own search, and a machine's key.
	`apps/nsh/src/composer-suggestions.ts query text !== null && (list === mentionFileList || (!list && text !== "")) ? text : null`: true,
	"apps/nsh/src/client/machine-search.ts mirror key": true,
	// Local submissions and callbacks, each identified by its argument.
	"apps/nsh/src/a2ui/reply.ts send key":                                                         true,
	"apps/nsh/src/a2ui/reply.ts send state.sentId":                                                true,
	`apps/nsh/src/Conversation.tsx send options.followUp === "steer"`:                             true,
	"apps/nsh/src/ProjectComposer.tsx send options.talk":                                          true,
	"apps/nsh/src/Guest.tsx send sentComposerMessage(message.filter((part) => !part.attachment))": true,
	"apps/nsh/src/local-sends.ts send entry":                                                      true,
	"apps/nsh/src/client/client.ts send session":                                                  true,
	"apps/nsh/src/client/guest.ts send session.id":                                                true,
	"apps/nsh/src/client/password-socket.ts send id":                                              true,
}

// webOnly are methods newer than some released Node that packages/app sends
// for the web client, which a Node serves itself, by the function that does.
var webOnly = map[string]string{
	"session.archiveLeaf":     ".archiveLeaf(",
	"session.archiveReviewed": ".archiveReviewed(",
}

type sent struct{ file, kind, name string }

func (s sent) String() string { return fmt.Sprintf("%s: %s %q", s.file, s.kind, s.name) }

func TestNshSendsOnlyWhatReleasedNodesServe(t *testing.T) {
	root := filepath.Join("..", "..")
	sources := map[string]string{}
	for _, path := range collectNshScannedFiles(t, root) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		sources[filepath.ToSlash(rel)] = string(data)
	}
	guard, err := os.ReadFile(filepath.Join(root, "apps/nsh/src/client/write-guard.ts"))
	if err != nil {
		t.Fatal(err)
	}
	methods := declaredMethods()
	if methods["pluginConfigure"] == (sent{kind: "command", name: "plugin.configure"}) &&
		guardedPluginConfigure(sources, string(guard)) {
		// Exclude only this call before names deduplicates sends in the same file.
		const file = "packages/app/src/plugins.ts"
		sources[file] = strings.Replace(sources[file], "return command(client, API.pluginConfigure, req);", "", 1)
	}
	if methods["sessionDismissTurn"] == (sent{kind: "command", name: "session.dismissTurn"}) &&
		guardedDismissTurn(sources, string(guard)) {
		const file = "packages/app/src/index.ts"
		sources[file] = strings.Replace(sources[file], "return this.#send(API.sessionDismissTurn, { sessionId, turn, expectedLastTurn });", "", 1)
	}
	if methods["providerAdminUI"] == (sent{kind: "query", name: "provider.adminUI"}) &&
		guardedProviderAdminUI(sources, string(guard)) {
		const file = "packages/app/src/index.ts"
		sources[file] = strings.Replace(sources[file], "return query(client, API.providerAdminUI, {});", "", 1)
	}
	accountSignIn := sent{file: "packages/app/src/agents.ts", kind: "channel", name: "provider.signIn"}
	guardedSignIn := guardedProviderSignIn(sources, string(guard))
	all, unread := names(sources, methods)
	for _, u := range unread {
		t.Errorf("%s: cannot tell which name this sends", u)
	}
	if len(all) < 100 {
		t.Fatalf("read only %d names; the scan no longer finds what nsh sends", len(all))
	}
	for file, src := range sources {
		for name, call := range webOnly {
			if strings.HasPrefix(file, "apps/nsh/") && strings.Contains(src, call) {
				t.Errorf("%s sends %s, which not every released Node serves", file, name)
			}
		}
	}
	files, err := filepath.Glob(filepath.Join("testdata", "released-api", "*.txt"))
	if err != nil || len(files) < 2 {
		t.Fatalf("released APIs: %v, %v", files, err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		release := strings.TrimSuffix(filepath.Base(file), ".txt")
		served := strings.Fields(strings.ReplaceAll(string(data), " ", ":"))
		for _, s := range all {
			if s == accountSignIn && guardedSignIn {
				continue
			}
			if _, web := webOnly[s.name]; web && strings.HasPrefix(s.file, "packages/app/") {
				continue
			}
			if !serves(served, s) {
				t.Errorf("%s does not serve %s", release, s)
			}
		}
	}
}

// Local accounts require a capable agent and a matching guarded channel.
func guardedProviderSignIn(sources map[string]string, guard string) bool {
	const client = "apps/nsh/src/client/client.ts"
	for file, src := range sources {
		if strings.HasPrefix(file, "apps/nsh/") && file != client && strings.Contains(src, "signInProvider") && file != "apps/nsh/src/NativeApp.tsx" {
			return false
		}
	}
	guard = withoutComments(guard)
	src := withoutComments(sources[client])
	return strings.Count(sources["packages/app/src/agents.ts"], "API.providerSignIn") == 1 &&
		strings.Count(guard, "API.providerSignIn") == 1 && strings.Contains(guard, "op(API.providerSignIn, {") &&
		strings.Contains(src, "guardWrites(remote);") && strings.Contains(src, "agent.id === provider.agent && agent.agentAccounts") &&
		strings.Count(src, "signInProvider(") == 2 && strings.Contains(src, "signInProvider(locked.remote, id)") &&
		strings.Count(sources["apps/nsh/src/NativeApp.tsx"], "signInProvider") == 1 &&
		strings.Contains(sources["apps/nsh/src/NativeApp.tsx"], "props.client.signInProvider(id)")
}

// Older Nodes lack plugin.configure. Only the guarded settings form may use it.
func guardedPluginConfigure(sources map[string]string, guard string) bool {
	const wrapper = "packages/app/src/plugins.ts"
	const client = "apps/nsh/src/client/plugins.ts"
	const page = "apps/nsh/src/Plugins.tsx"
	for file, src := range sources {
		if file != client && file != wrapper && strings.Contains(src, "configurePlugin") {
			return false
		}
		if file != page && strings.Contains(src, ".plugins.configure(") {
			return false
		}
	}
	guard = withoutComments(guard)
	settings := withoutComments(sources[page])
	return strings.Count(guard, "API.pluginConfigure") == 1 && strings.Contains(guard, "op(API.pluginConfigure, {") &&
		strings.Contains(withoutComments(sources["apps/nsh/src/client/client.ts"]), "guardWrites(remote);") &&
		strings.Count(sources[wrapper], "configurePlugin") == 1 &&
		strings.Contains(sources[wrapper], "export function configurePlugin(") &&
		strings.Count(sources[client], "configurePlugin") == 2 && // import and call
		strings.Contains(withoutComments(sources[client]), "configurePlugin(withSignal(remote, sig), {") &&
		strings.Count(settings, ".plugins.configure(") == 1 &&
		strings.Contains(settings, `pluginConfigureWritesStatus(writes("configure")) === "needs-update"`) &&
		strings.Contains(settings, "configureNeedsUpdate={configureNeedsUpdate()}")
}

// Older Nodes lack session.dismissTurn. Only the guarded conversation flow may use it.
func guardedDismissTurn(sources map[string]string, guard string) bool {
	const wrapper = "packages/app/src/index.ts"
	const client = "apps/nsh/src/client/client.ts"
	const view = "apps/nsh/src/Conversation.tsx"
	for file, src := range sources {
		if strings.HasPrefix(file, "apps/nsh/") && file != client && file != view && strings.Contains(withoutComments(src), "dismissTurn") {
			return false
		}
	}
	guard = withoutComments(guard)
	clientSrc := withoutComments(sources[client])
	viewSrc := withoutComments(sources[view])
	return strings.Count(sources[wrapper], "API.sessionDismissTurn") == 1 &&
		strings.Count(guard, "API.sessionDismissTurn") == 1 && strings.Contains(guard, "op(API.sessionDismissTurn, {") &&
		strings.Contains(clientSrc, "guardWrites(remote);") &&
		strings.Contains(clientSrc, "new AppCommands(withSignal(locked.remote, sig)).dismissTurn(") &&
		strings.Contains(viewSrc, `props.client.wantWrites("failed-turn", rawFailedActions().size > 0)`) &&
		strings.Contains(viewSrc, `props.client.writesFor(["session.dismissTurn"]) === "allowed"`)
}

// Older Nodes lack provider.adminUI. Only the guarded provider flow may use it.
func guardedProviderAdminUI(sources map[string]string, guard string) bool {
	const wrapper = "packages/app/src/index.ts"
	const client = "apps/nsh/src/client/client.ts"
	const nav = "apps/nsh/src/provider-navigation.ts"
	const app = "apps/nsh/src/NativeApp.tsx"
	for file, src := range sources {
		if strings.HasPrefix(file, "apps/nsh/") &&
			file != client &&
			file != nav &&
			file != app &&
			strings.Contains(withoutComments(src), "providerAdminUI") {
			return false
		}
		if strings.HasPrefix(file, "apps/nsh/") &&
			file != client &&
			strings.Contains(withoutComments(src), "getProviderAdminUI") {
			return false
		}
	}
	guard = withoutComments(guard)
	clientSrc := withoutComments(sources[client])
	navSrc := withoutComments(sources[nav])
	return strings.Count(sources[wrapper], "API.providerAdminUI") == 1 &&
		strings.Count(guard, "API.providerAdminUI") == 2 &&
		strings.Contains(guard, "op(API.providerAdminUI, {") &&
		strings.Contains(clientSrc, "guardWrites(remote);") &&
		strings.Contains(clientSrc, `this.writesFor(["provider.adminUI"]) !== "allowed"`) &&
		strings.Contains(clientSrc, "getProviderAdminUI(withSignal(locked.remote, sig))") &&
		strings.Contains(navSrc, `props.client.writesFor(["provider.adminUI"])`)
}

// A scan that misses a sender would pass whatever it sends.
func TestNshNameScanCatches(t *testing.T) {
	served := []string{"command:queue.remove", "query:git.changes", "collection:queue/*"}
	methods := map[string]sent{
		"queueRemove": {kind: "command", name: "queue.remove"},
		"queueGone":   {kind: "command", name: "session.unqueue"},
	}
	for name, c := range map[string]struct {
		src  string
		good bool
	}{
		"served":              {`client.command(declared(API.queueRemove).name, args)`, true},
		"served collection":   {"const q = (id: string) => `queue/${id}`; remote.mirror(q(id), take)", true},
		"old literal":         {`commandResult(client, "session.unqueue", args)`, false},
		"old declaration":     {`this.#send(API.queueGone, {})`, false},
		"quoted send":         {`this.#send('session.unqueue', {})`, false},
		"known send":          {`this.#send('queue.remove', {})`, true},
		"computed send":       {`this.#send(methods[index], {})`, false},
		"computed helper":     {`send(client, choose(), args)`, false},
		"channel payload":     {`ch.send(bytes)`, true},
		"nested query":        {`client.query<Page<Result>>("new.method", args)`, false},
		"nested command":      {`client.command<Map<string, Page<Item>>>("queue.remove", args)`, true},
		"unclosed type":       {`client.query<Page<Result>("new.method", args)`, false},
		"indirect generic":    {`const ask = client.query<Page<Result>>; ask(name, args)`, false},
		"indirect method":     {`const ask = client.query; ask(name, args)`, false},
		"quoted type":         {`client.query<Page<"a\">b">>("git.changes", args)`, true},
		"collection type":     {`let store: CollectionStore<Page<Result>>;`, true},
		"command as query":    {`client.query("queue.remove", args)`, false},
		"declared as query":   {`client.query(declared(API.queueRemove).name, args)`, false},
		"query as command":    {`command(client, "git.changes")`, false},
		"command as channel":  {`client.openChannel(declared(API.queueRemove).name)`, false},
		"unknown collection":  {`remote.mirror("queues", take)`, false},
		"name from elsewhere": {`client.command(chosen, args)`, false},
		"local mirror":        {`mirror("queue/", (held) => take(held))`, true},
		"local mirror, wrong": {`mirror("queues", (held) => take(held))`, false},
		"a definition":        {`mirror(collection: string, copy?: Copy) {}`, true},
		"in a comment":        {`// client.command("session.unqueue")`, true},
	} {
		all, unread := names(map[string]string{"packages/app/src/a.ts": c.src}, methods)
		good := len(unread) == 0
		for _, s := range all {
			good = good && serves(served, s)
		}
		if good != c.good {
			t.Errorf("%s: accepted %v, want %v (%v, %v)", name, good, c.good, all, unread)
		}
	}
}

func serves(served []string, s sent) bool {
	if s.kind == "write" {
		return slices.Contains(served, "command:"+s.name) || slices.Contains(served, "channel:"+s.name)
	}
	for _, one := range served {
		kind, name, _ := strings.Cut(one, ":")
		if kind != s.kind {
			continue
		}
		if prefix, ok := strings.CutSuffix(name, "*"); name == s.name || ok && strings.HasPrefix(s.name, prefix) {
			return true
		}
	}
	return false
}

// declaredMethods are the methods by the names TypeScript gives them.
func declaredMethods() map[string]sent {
	methods := map[string]sent{}
	services := apppb.File_vandra_app_v1_api_proto.Services()
	for i := range services.Len() {
		of := services.Get(i).Methods()
		for j := range of.Len() {
			m := of.Get(j)
			d := proto.GetExtension(m.Options(), apppb.E_Method).(*apppb.Method)
			name := string(m.Name())
			kind := strings.ToLower(strings.TrimPrefix(d.Kind.String(), "METHOD_KIND_"))
			methods[strings.ToLower(name[:1])+name[1:]] = sent{kind: kind, name: d.Name}
		}
	}
	return methods
}

func withoutComments(src string) string {
	return commentRe.ReplaceAllStringFunc(src, func(s string) string {
		if s[0] == '/' {
			return " "
		}
		return s
	})
}

// names are what sources send or read, and the senders whose name could
// not be told.
func names(sources map[string]string, methods map[string]sent) (all []sent, unread []string) {
	consts := map[string]string{}
	for file, src := range sources {
		src = withoutComments(src)
		sources[file] = src
		if !strings.HasPrefix(file, "packages/app/") {
			continue
		}
		for _, m := range constRe.FindAllStringSubmatch(src, -1) {
			consts[m[1]] = m[2]
		}
	}
	for file, src := range sources {
		// Every method named, however it comes to be sent.
		for _, m := range apiRefRe.FindAllStringSubmatch(src, -1) {
			if d, ok := methods[m[1]]; ok {
				all = append(all, sent{file, d.kind, d.name})
			} else {
				unread = append(unread, file+" API."+m[1])
			}
		}
		// The operations whose refusal makes a settings page read-only.
		if file == "apps/nsh/src/NativeApp.tsx" {
			from, to := strings.Index(src, "const networkSectionOps"), strings.Index(src, "const settingPages")
			if from < 0 || to < from {
				unread = append(unread, file+" networkSectionOps")
			} else {
				for _, m := range quotedRe.FindAllStringSubmatch(src[from:to], -1) {
					all = append(all, sent{file, "write", m[1]})
				}
			}
		}
		for _, m := range aliasRe.FindAllStringSubmatch(src, -1) {
			unread = append(unread, file+" "+m[1]+" indirect call")
		}
		for _, at := range sendRe.FindAllStringSubmatchIndex(src, -1) {
			if defineRe.MatchString(src[:at[0]]) || at[0] > 0 && src[at[0]] == '#' {
				continue
			}
			method, callee := at[2] >= 0, src[at[4]:at[5]]
			start := at[1]
			if src[start-1] == '<' {
				end := typeEnd(src, start)
				if end < 0 {
					unread = append(unread, file+" "+callee+" type arguments")
					continue
				}
				tail := strings.TrimLeft(src[end:], " \t\r\n")
				if !strings.HasPrefix(tail, "(") {
					// CollectionStore<Session> also appears as a type.
					if callee != "CollectionStore" {
						unread = append(unread, file+" "+callee+" indirect call")
					}
					continue
				}
				start = len(src) - len(tail) + 1
			}
			args := arguments(src[start:])
			kind, arg := "", 0
			switch callee {
			case "query":
				kind = "query"
			case "command", "commandResult", "send":
				kind = "command"
			case "openChannel":
				kind = "channel"
			case "log", "feed":
				kind = callee
			case "writeBlob":
				kind = "blob_write"
			case "openBlob":
				kind = "blob"
			default:
				kind = "collection"
			}
			if callee == "follow" || callee == "CollectionStore" || !method && callee != "openChannel" && callee != "mirror" {
				arg = 1
			}
			// Other things are called send, log and query too: a Node's
			// take a name, and their helpers a client before it.
			if len(args) <= arg || parameterRe.MatchString(args[0]) {
				continue
			}
			expr := args[arg]
			if callee == "send" && method && len(args) == 1 {
				if payloadRe.MatchString(src[:at[0]]) || file == "apps/nsh/src/client/terminal-stream.ts" && strings.HasPrefix(expr, "{ case:") {
					continue
				}
			}
			if name, ok := strings.CutPrefix(strings.TrimSuffix(strings.TrimPrefix(expr, "declared("), ").name"), "API."); ok {
				if d, known := methods[name]; known {
					all = append(all, sent{file, kind, d.name})
					continue
				}
			}
			value := expr
			if call := callRe.FindStringSubmatch(expr); call != nil {
				value = call[1]
			}
			if known, ok := consts[value]; ok {
				value = known
			}
			if m := stringRe.FindStringSubmatch(value); m != nil {
				all = append(all, sent{file, kind, m[1] + m[2]})
			} else if m := prefixRe.FindStringSubmatch(value); m != nil {
				all = append(all, sent{file, kind, m[1]})
			} else if sender := file + " " + callee + " " + expr; !passed[sender] {
				unread = append(unread, sender)
			}
		}
	}
	slices.SortFunc(all, func(a, b sent) int { return strings.Compare(a.String(), b.String()) })
	slices.Sort(unread)
	return slices.Compact(all), slices.Compact(unread)
}

// typeEnd starts after the opening <. A function type's arrow and quoted
// literals do not close the enclosing type argument list.
func typeEnd(src string, start int) int {
	depth, quote := 1, byte(0)
	for i := start; i < len(src); i++ {
		c := src[i]
		switch {
		case quote != 0:
			switch c {
			case '\\':
				i++
			case quote:
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '<':
			depth++
		case c == '>' && src[i-1] != '=':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// arguments are those of the call whose opening parenthesis precedes src.
func arguments(src string) []string {
	var out []string
	var arg strings.Builder
	end := func() {
		if a := strings.Join(strings.Fields(arg.String()), " "); a != "" {
			out = append(out, a)
		}
		arg.Reset()
	}
	depth, quote := 0, byte(0)
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case quote != 0:
			if c == '\\' && i+1 < len(src) {
				arg.WriteByte(c)
				i++
				c = src[i]
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case strings.IndexByte("([{", c) >= 0:
			depth++
		case strings.IndexByte(")]}", c) >= 0:
			if depth == 0 {
				end()
				return out
			}
			depth--
		case c == ',' && depth == 0:
			end()
			continue
		}
		arg.WriteByte(c)
	}
	return out
}
