package node

import (
	"errors"
	"strings"
)

func answerPairing(waiting *pairings, request string) (string, error) {
	fields := strings.Split(request, " ")
	if len(fields) != 3 || (fields[1] != "allow" && fields[1] != "deny") {
		return "", errors.New("usage: pairing allow|deny <code>")
	}
	if err := waiting.answerCode(fields[2], fields[1] == "allow"); err != nil {
		return "", err
	}
	if fields[1] == "allow" {
		return "allowed", nil
	}
	return "denied", nil
}
