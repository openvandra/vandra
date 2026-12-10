package app

const secretDescription = `Ask the user, in a private card on their own devices, for values only they have: a token, an API key, a password, a PIN, a pairing code, a sudo password. Never ask for these in the conversation, and never hand the asking to another session: call this instead, at once, rather than offering to. Not for access you already have.
The values are kept out of the conversation, in files on this Node only this user may read. Returns {status:"saved", file} (or files by field name), "declined", or "timed_out". Read a file only inside the command that uses it, as "$(cat <file>)", and never print, echo or copy its contents; for sudo, sudo -S -p '' <cmd> < "<file>". The files are removed after 24 hours or when this session is archived.
label: what is asked for, as "CI API token". reason: what it is for and where the user finds it; a page to get it from goes in url (shown as a button).
fields: for several values in one card, such as a user name and a password, each {name, label}; secret:false shows it as it is typed, as a user name; multiline:true takes several lines, as a private key. Omitted: one value, in file.
value: a secret the user has already pasted in this conversation, kept in a file with no card, so that what follows uses the file and not the value; give it alone.
timeout_s: how long to wait for the user (default 600, at most 3600).`

const secretSchema = `{"type":"object","properties":{
"label":{"type":"string"},
"reason":{"type":"string"},
"url":{"type":"string"},
"fields":{"type":"array","maxItems":8,"items":{"type":"object","properties":{
"name":{"type":"string","pattern":"^[A-Za-z][A-Za-z0-9_]{0,31}$"},
"label":{"type":"string"},
"secret":{"type":"boolean"},
"multiline":{"type":"boolean"}},"required":["name","label"],"additionalProperties":false}},
"value":{"type":"string"},
"timeout_s":{"type":"integer","minimum":1,"maximum":3600}},"additionalProperties":false}`
