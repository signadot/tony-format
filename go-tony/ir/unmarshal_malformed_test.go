package ir

import (
	"encoding/json"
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
