package app

// What the model reads of each messaging tool. The routing advice in them
// matters: models otherwise message whatever session looks closest.

const listSchema = `{"type":"object","properties":{
"scope":{"type":"string","enum":["project","node","network"]},
"query":{"type":"string"}},"additionalProperties":false}`

const sendSchema = `{"type":"object","properties":{
"to":{"type":"string","description":"session uri"},
"text":{"type":"string"},
"reply":{"type":"boolean"},
"wait_seconds":{"type":"number","minimum":0,"maximum":3600}},"required":["to","text"],"additionalProperties":false}`

const waitSchema = `{"type":"object","properties":{
"messages":{"type":"array","items":{"type":"string"}},
"timeout_seconds":{"type":"number","minimum":0,"maximum":3600}},"required":["timeout_seconds"],"additionalProperties":false}`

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

const updateSchema = `{"type":"object","properties":{
"session":{"type":"string","description":"session uri; default your own"},
"title":{"type":"string"},
"provider":{"type":"string"},
"model":{"type":"string"},
"effort":{"type":"string"},
"permission":{"type":"string"}},"additionalProperties":false}`

const stopSchema = `{"type":"object","properties":{
"session":{"type":"string","description":"session uri"}},"required":["session"],"additionalProperties":false}`

const readSchema = `{"type":"object","properties":{
"session":{"type":"string","description":"session uri"},
"before":{"type":"string","description":"cursor from a previous read"},
"limit":{"type":"integer","minimum":1,"maximum":200}},"required":["session"],"additionalProperties":false}`
