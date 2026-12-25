package main

import (
	"encoding/binary"
	"encoding/json"
)

// What lines were read as is the one answer in protobuf's binary form
// rather than JSON. A plugin with generated protobuf code marshals a
// PluginLinesRead; this one has a few fields to write and does it by hand.
// The numbers are the fields' in agent_plugin.proto and app.proto.

// linesRead is a PluginLinesRead of lines, each with its newline. Every
// line is answered, with the bytes it takes, also one with nothing to show.
func linesRead(lines [][]byte, project bool) []byte {
	out := []byte{} // not nil, which would be null in JSON
	for _, l := range lines {
		read := number(nil, 1, uint64(len(l))) // PluginLineRead.size
		if project {
			if item := itemOf(l); item != nil {
				read = field(read, 2, item) // PluginLineRead.items
			}
		}
		out = field(out, 1, read) // PluginLinesRead.lines
	}
	return out
}

// itemOf is the Item a line shows as, nil if none. It depends on the line
// alone, so the item has the same id each time the line is read.
func itemOf(line []byte) []byte {
	var e entry
	if json.Unmarshal(line, &e) != nil || e.ID == "" {
		return nil
	}
	item := field(nil, 1, []byte(e.ID)) // Item.id
	text := field(nil, 1, []byte(e.Text))
	switch e.Role {
	case "user":
		item = field(item, 2, text) // Item.user, UserMessage.text
	case "agent":
		item = field(item, 3, text) // Item.agent, AgentMessage.text
	case "interruption":
		item = field(item, 8, nil) // Item.interruption, which is empty
	default:
		return nil
	}
	return number(item, 10, uint64(e.At)) // Item.at_ms
}

// number appends a field holding an integer.
func number(b []byte, field int, v uint64) []byte {
	b = binary.AppendUvarint(b, uint64(field)<<3)
	return binary.AppendUvarint(b, v)
}

// field appends a field holding bytes: a string or another message.
func field(b []byte, field int, v []byte) []byte {
	b = binary.AppendUvarint(b, uint64(field)<<3|2)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}
