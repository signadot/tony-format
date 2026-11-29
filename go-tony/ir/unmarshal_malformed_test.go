package ir

import (
	"encoding/json"
	"strconv"
	"testing"
)

// The IR JSON reader's refusals -- an object without one value per field, a merge
// key over a value which is not a string, an int key beside a string key -- are
// conformance/refuse.txtar 066-070.

// A null field key is a string key. The branch saying so was undone by the line
// after it, so the one shape it exists to accept was rejected with the very error
// it exists to prevent.
func TestUnmarshalTakesANullFieldKeyAsAString(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		ok   bool
	}{
		{
			name: "a null key beside a string key",
			src:  `{"type":"Object","fields":[{"type":"Null"},{"type":"String","string":"b"}],"values":[{"type":"String","string":"x"},{"type":"Null"}]}`,
			ok:   true,
		},
		{
			name: "two null keys",
			src:  `{"type":"Object","fields":[{"type":"Null"},{"type":"Null"}],"values":[{"type":"String","string":"x"},{"type":"String","string":"y"}]}`,
			ok:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n Node
			err := json.Unmarshal([]byte(tc.src), &n)
			if tc.ok && err != nil {
				t.Errorf("refused: %v", err)
			}
			if !tc.ok && err == nil {
				t.Error("accepted mixed key types")
			}
		})
	}
}

// A node read from IR JSON has the links the parser and Clone give it. A line
// comment's Parent was left nil, and the encoder, writing comments, followed it and
// panicked on a document whose last value had one; an int key's ParentField, on
// the key and its value, was "" where the parser writes the key's decimal
// (y0negsbdh12krhva1dng).
func TestUnmarshalLinksAsTheParserDoes(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		check     func(n *Node) string
	}{
		{
			name: "a line comment belongs to its node",
			src:  `{"type":"Null","comment":{"type":"Comment","lines":[" # c"]}}`,
			check: func(n *Node) string {
				if n.Comment.Parent != n {
					return "the line comment's Parent is not its node"
				}
				return ""
			},
		},
		{
			name: "an int key's field and value name the key",
			src:  `{"type":"Object","tag":"!sparsearray","fields":[{"type":"Number","int":7}],"values":[{"type":"Null"}]}`,
			check: func(n *Node) string {
				if f, v := n.Fields[0].ParentField, n.Values[0].ParentField; f != "7" || v != "7" {
					return "ParentField is " + strconv.Quote(f) + " on the key and " + strconv.Quote(v) + " on the value, want \"7\""
				}
				return ""
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := &Node{}
			if err := json.Unmarshal([]byte(tc.src), n); err != nil {
				t.Fatal(err)
			}
			if msg := tc.check(n); msg != "" {
				t.Error(msg)
			}
		})
	}
}
