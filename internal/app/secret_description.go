package app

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
