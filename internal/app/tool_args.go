package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/openvandra/vandra/internal/app/internal/api"
	"google.golang.org/protobuf/proto"
)

// renamedArgs are, by tool, the arguments earlier releases took under
// another name or shape, and what to pass now.
var renamedArgs = map[string]map[string]string{
	"request_secret": {
		"secret": "pass shown: true for a value that need not be hidden",
	},
	"session_create": {
		"from": "to copy a session, pass its uri as copy",
	},
	"browser_act": {
		"action": "pass one of navigate (a URL), go (-1 back, 1 forward), reload, close, click or type",
		"target": "pass it inside click or type",
		"url":    "pass it as navigate",
		"text":   "pass it inside type",
		"submit": "pass it inside type",
	},
}

var unknownField = regexp.MustCompile(`unknown field "([^"]+)"`)

// toolRequest reads a tool's arguments, raw, as its method's request, req:
// the JSON form of the request message, its fields by their names in the
// tool's schema.
func toolRequest(tool string, raw json.RawMessage, req proto.Message) error {
	err := api.Decode(raw, req)
	if err == nil {
		return nil
	}
	if m := unknownField.FindStringSubmatch(err.Error()); m != nil {
		if now, ok := renamedArgs[tool][m[1]]; ok {
			return fmt.Errorf("%s takes no %s: %s", tool, m[1], now)
		}
		return fmt.Errorf("%s takes no argument %q", tool, m[1])
	}
	return errors.New("arguments: " + err.Error())
}
