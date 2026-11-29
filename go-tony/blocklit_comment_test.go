package tony

import (
	"bytes"
	"strings"
	"testing"

	"github.com/signadot/tony-format/go-tony/encode"
	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/parse"
)

// A comment on a block literal's opening line is the literal's line comment: the
// cases are conformance/comments.txtar 079-085, and parse.txtar 061-064 with
// comments dropped.

// encString encodes a document the way `o v` and `o v -c` write it.
func encString(doc *ir.Node, comments bool) (string, error) {
	buf := &bytes.Buffer{}
	if err := encode.Encode(doc, buf, encode.EncodeComments(comments)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// literalString finds the one string in the document and answers what it holds.
func literalString(t *testing.T, doc *ir.Node) string {
	t.Helper()
	var found *ir.Node
	err := doc.Visit(func(n *ir.Node, isPost bool) (bool, error) {
		if !isPost && n.Type == ir.StringType && found == nil {
			found = n
		}
		return true, nil
	})
	if err != nil {
		t.Fatalf("visit: %s", err)
	}
	if found == nil {
		t.Fatal("no string in the document")
	}
	return found.String
}

// The comment is on the literal and stays there: it is not a head comment, so it does
// not merge with one, and it does not become a comment on the enclosing field.
func TestBlockLit_OpeningLineCommentIsALineComment(t *testing.T) {
	doc, err := parse.Parse([]byte("# above\n| # beside\n  ape\n"), parse.ParseComments(true))
	if err != nil {
		t.Fatalf("parse: %s", err)
	}
	if doc.Type != ir.CommentType {
		t.Fatalf("the head comment did not wrap the value; got %s", doc.Type)
	}
	if want := []string{"# above"}; !equalLines(doc.Lines, want) {
		t.Errorf("the head comment holds %q, want %q", doc.Lines, want)
	}
	val := doc.Values[0]
	if val.Comment == nil {
		t.Fatal("the opening line's comment is not on the literal")
	}
	if want := []string{" # beside"}; !equalLines(val.Comment.Lines, want) {
		t.Errorf("the line comment holds %q, want %q", val.Comment.Lines, want)
	}
}

func equalLines(a, b []string) bool {
	return strings.Join(a, "\x00") == strings.Join(b, "\x00")
}
