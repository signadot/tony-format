package parse

import (
	"os"
	"testing"

	"github.com/signadot/tony-format/go-tony/encode"
)

// TestParseOK holds what go-tony accepts and the format does not state, so it is
// not in conformance/parse.txtar with the rest of what this test held: a
// block-style document indented with tabs.
func TestParseOK(t *testing.T) {
	for _, in := range []string{"\n\t\t- 0 # comment\n\t\t- z"} {
		if _, err := Parse([]byte(in)); err != nil {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestParseMulti(t *testing.T) {
	in := `
doc1: true
---
doc2: false
---
doc3:
- 1
- 2
`
	nodes, err := ParseMulti([]byte(in))
	if err != nil {
		t.Fatalf("ParseMulti failed: %v", err)
	}

	if len(nodes) != 3 {
		t.Fatalf("expected 3 documents, got %d", len(nodes))
	}

	// Verify content
	if nodes[0].Fields[0].String != "doc1" {
		t.Errorf("doc1 key mismatch")
	}
	if nodes[1].Fields[0].String != "doc2" {
		t.Errorf("doc2 key mismatch")
	}
	if len(nodes[2].Values[0].Values) != 2 {
		t.Errorf("doc3 array length mismatch")
	}
}

func TestParseMultiWithNullKey(t *testing.T) {
	in := `
define:
  "null": !irtype null
---
define:
  "null": !irtype null
  object(t): !and
  - .[object]
  - !all.t null
`
	nodes, err := ParseMulti([]byte(in))
	if err != nil {
		t.Fatalf("ParseMulti failed: %v", err)
	}

	if len(nodes) != 2 {
		t.Fatalf("expected 2 documents, got %d", len(nodes))
	}
}

func TestBadParse(t *testing.T) {
}

// TestParseYAMLImplicitNull tests that YAML implicit nulls are parsed correctly.
// This is issue #109: helm templates can produce implicit nulls.
func TestParseYAMLImplicitNull(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantNull bool
	}{
		{
			name:     "implicit null with sibling",
			input:    "key:\nsibling: value",
			wantNull: true,
		},
		{
			name:     "implicit null at EOF with newline",
			input:    "key:\n",
			wantNull: true,
		},
		{
			name:     "implicit null at EOF no newline",
			input:    "key:",
			wantNull: true,
		},
		{
			name:     "multiple implicit nulls",
			input:    "a:\nb:\nc: value",
			wantNull: true,
		},
		{
			name:     "nested value is not implicit null",
			input:    "parent:\n  child: value",
			wantNull: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node, err := Parse([]byte(tt.input), ParseYAML())
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			if node == nil {
				t.Fatal("Parse returned nil")
			}
			// Check that we can encode it back
			encoded := encode.MustString(node)
			if tt.wantNull && !containsNull(encoded) {
				t.Errorf("expected null in output, got:\n%s", encoded)
			}
		})
	}
}

func containsNull(s string) bool {
	return len(s) >= 4 && (s == "null" || s[len(s)-5:] == "null\n" ||
		indexOf(s, "null\n") >= 0 || indexOf(s, ": null") >= 0)
}

func indexOf(s, substr string) int {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

// TestParseLeadingDocSep tests that Parse handles YAML files starting with ---
// This is issue #106: controller-gen produces YAML files that start with ---
func TestParseLeadingDocSep(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{
			name: "leading doc sep",
			in:   "---\nkey: value",
		},
		{
			name: "leading doc sep with newline",
			in:   "---\n\nkey: value",
		},
		{
			name: "multiple leading doc seps",
			in:   "---\n---\nkey: value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node, err := Parse([]byte(tt.in), ParseYAML())
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			if node == nil {
				t.Fatal("Parse returned nil node")
			}
			// Verify the content was parsed correctly
			if len(node.Fields) == 0 || node.Fields[0].String != "key" {
				t.Errorf("Expected key 'key', got fields: %v", node.Fields)
			}
		})
	}
}

// TestAssociateCommentsEmptyValues tests that associateComments handles
// comment nodes with empty Values arrays without panicking.
// This is issue #105: panic when parsing build.tony with comments
func TestAssociateCommentsEmptyValues(t *testing.T) {
	// This test verifies the fix for issue #105
	// The exact input that triggers the issue may vary, but the fix ensures
	// that empty Values arrays are handled gracefully
	inputs := []string{
		"# comment\n[]",
		"# comment\n{}",
		"# comment only",
		"[]\n# trailing comment",
	}

	for _, in := range inputs {
		t.Run(in, func(t *testing.T) {
			// This should not panic
			_, err := Parse([]byte(in), ParseComments(true))
			// We don't check the error - we just want to ensure no panic
			_ = err
		})
	}
}

func TestParseBaseTony(t *testing.T) {
	data, err := os.ReadFile("../schema/base.tony")
	if err != nil {
		t.Skipf("base.tony not found: %v", err)
		return
	}

	node, err := Parse(data)
	if err != nil {
		t.Fatalf("Failed to parse base.tony: %v", err)
	}

	if node == nil {
		t.Fatal("Parsed node is nil")
	}

	t.Logf("Successfully parsed base.tony")
}

func TestParseSchemaTony(t *testing.T) {
	data, err := os.ReadFile("../schema/schema.tony")
	if err != nil {
		t.Skipf("schema.tony not found: %v", err)
		return
	}

	nodes, err := ParseMulti(data)
	if err != nil {
		t.Fatalf("Failed to parse schema.tony: %v", err)
	}

	if len(nodes) == 0 {
		t.Fatal("No nodes parsed from schema.tony")
	}

	t.Logf("Successfully parsed schema.tony: %d documents", len(nodes))
}
