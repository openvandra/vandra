package app

// renamedTools are the tools earlier releases offered under another name.
// An agent that learned the old name, in an earlier turn or from its notes,
// is told the new one rather than that there is none.
var renamedTools = map[string]string{
	"session_start":    "session_create",
	"session_send":     "message_send",
	"session_wait":     "message_wait",
	"session_stop":     "turn_cancel",
	"show_files":       "file_show",
	"turn_show":        "file_show",
	"browser_pages":    "browser_list",
	"browser_click":    "browser_act",
	"browser_type":     "browser_act",
	"browser_navigate": "browser_act",
	"browser_close":    "browser_act",
}

// NoTool says there is no tool name, and what it is called now if it was
// renamed.
func NoTool(name string) string {
	if now, ok := renamedTools[name]; ok {
		return "no tool " + name + ": it is now " + now
	}
	return "no tool " + name
}
