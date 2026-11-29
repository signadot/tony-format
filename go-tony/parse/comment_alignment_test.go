package parse

import "testing"

// Where comments go is conformance/comments.txtar; this file's tables moved
// there. What stays is the one case that has no IR to record: a document of
// nothing but a comment holds no value, so Parse answers (nil, nil).
func TestCommentOnlyDocumentIsNoDocument(t *testing.T) {
	node, err := Parse([]byte("# just a comment"), ParseComments(true))
	if err != nil {
		t.Fatal(err)
	}
	if node != nil {
		t.Errorf("got %v with %d values, want no document", node.Type, len(node.Values))
	}
}
