package token

import (
	"fmt"
)

// mString scans a block-style string: a quoted string and the further quoted
// strings at the same indent which continue it.
//
// more says whether the data can still grow.  Whether another string follows is
// a question about the bytes AFTER the one just read, so a buffer which ends
// before them cannot answer it -- and answering "no continuation" there split
// one multiline string into two separate strings, with no error: a value silently
// different from the same bytes read whole (75g1kbpdh12krs09gdn0).
//
// scan is how each quoted string is scanned: bsEscQuoted, or a tokenizer's scan which
// remembers how far it got (Tokenizer.scanQuoted), told the absolute offset the string
// begins at.
//
// kept, where it is not nil, is what an earlier scan of this same string found before it ran
// out of data, and where this one leaves what it finds: the strings found whole, with their
// comments, and where the next begins. The scan takes up there, so a string of many lines
// has each read once however often it is asked for again, where reading every line again
// at every refill cost the square of their number.
func mString(d []byte, start, indent int, posDoc *PosDoc, more bool, scan func(d []byte, abs int) (int, error), kept *mStringScan) ([]Token, int, error) {
	i := 0
	n := len(d)
	res := []Token{}
	if kept != nil && kept.ok && kept.abs == start && kept.i <= n {
		// The kept tokens themselves, not a copy of them, which at every refill would cost
		// the square of their number: this scan appends past them, and what it appends is
		// either kept in its turn or, past what is kept, written over by the next scan.
		i, res = kept.i, kept.toks
	}
	for i < n {
		if kept != nil {
			// What stands at the head of each string: everything before it is settled, its
			// comment and whether another follows read with the bytes to answer in hand.
			*kept = mStringScan{ok: true, abs: start, i: i, toks: res}
		}
		toks, off, err := mStringOne(d[i:], start+i, indent, posDoc, scan)
		if err != nil {
			// Keep err in the chain. The caller tests it for ErrUnterminated
			// to decide whether the string merely runs past the end of the
			// buffer and needs a refill; rewriting it outright turned every
			// block-style string in a document larger than the buffer into a
			// document failure. start+i is the absolute offset — posDoc.Pos
			// wants one, and i alone is relative to this slice.
			return nil, 0, NewTokenizeErr(
				fmt.Errorf("%w: %w", ErrMultilineString, err), posDoc.Pos(start+i))
		}
		res = append(res, toks...)
		i += off
		// Check for comment on the same line as the string we just processed
		commentOnSameLine, commentOff := checkCommentOnSameLine(d[i:], start+i, posDoc)
		res = append(res, *commentOnSameLine)
		i += commentOff
		// Check for next string
		x, comments, ranOut := nextMString(d[i:], indent, start+i, posDoc)
		res = append(res, comments...)
		if ranOut && more {
			// ErrUnterminated is what the tokenizer reads as "refill and retry".
			return nil, 0, NewTokenizeErr(
				fmt.Errorf("%w: %w", ErrMultilineString, ErrUnterminated), posDoc.Pos(start+i))
		}
		if x == -1 {
			break
		}
		i += x
	}
	return msMergeToks(res), i, nil
}

// mStringScan is what a scan of the multiline string beginning at absolute offset abs found
// before it ran out of data: toks, the tokens of the strings found whole, and i, where the
// next string begins.
type mStringScan struct {
	ok   bool
	abs  int
	i    int
	toks []Token
}

// checkCommentOnSameLine checks if there's a comment immediately after the current position
// (on the same line as the string we just processed). Returns the comment token and offset if found.
func checkCommentOnSameLine(d []byte, start int, posDoc *PosDoc) (*Token, int) {
	whitespaceStart := -1
	commentStart := -1
	inComment := false

	for i, c := range d {
		switch c {
		case '\n':
			// End of line - if we were in a comment, return it
			if inComment && commentStart != -1 {
				commentBytes := d[commentStart:i] // Exclude newline
				posDoc.nl(start + i)
				return &Token{
					Type:  TLineComment,
					Pos:   posDoc.Pos(start + commentStart),
					Bytes: commentBytes,
				}, i + 1 // Include newline in offset
			}
			// No comment found on this line
			return &Token{Type: TLineComment, Pos: posDoc.Pos(start)}, 0
		case '#':
			if !inComment {
				if whitespaceStart == -1 {
					whitespaceStart = i
				}
				commentStart = whitespaceStart
				inComment = true
			}
		case ' ':
			if !inComment && commentStart == -1 {
				if whitespaceStart == -1 {
					whitespaceStart = i
				}
			}
		default:
			if inComment {
				// Continue reading comment until newline
				continue
			}
			// Non-whitespace, non-comment character means no comment on this line
			return &Token{
				Type: TLineComment,
				Pos:  posDoc.Pos(start),
			}, 0
		}
	}
	// End of input, check if we found a comment
	if inComment && commentStart != -1 {
		commentBytes := d[commentStart:]
		return &Token{
			Type:  TLineComment,
			Pos:   posDoc.Pos(start + commentStart),
			Bytes: commentBytes,
		}, len(d)
	}
	return &Token{Type: TLineComment, Pos: posDoc.Pos(start)}, 0
}

// nextMString answers the offset of the next string which continues this one, -1
// when something else comes first, and ranOut when the data ended before either
// could be seen -- a question its caller answers with the next read.
func nextMString(d []byte, desOff, start int, posDoc *PosDoc) (offset int, comments []Token, ranOut bool) {
	indents := 0
	inComment := false

	for i, c := range d {
		switch c {
		case '\n':
			// nl() now handles bounds checking internally, safe to call in both contexts
			posDoc.nl(start + i)
			indents = 0
			inComment = false
		case '#':
			// Start of comment - skip until newline
			inComment = true
		case ' ':
			if !inComment {
				indents++
			}
		case '"', '\'':
			if !inComment && indents == desOff {
				// Found next string - comments are handled by checkCommentOnSameLine
				return i, []Token{}, false
			}
		default:
			if inComment {
				// Continue skipping comment until newline
				continue
			}
			// Non-whitespace, non-quote, non-comment character before finding next string at correct indent
			return -1, nil, false
		}
	}
	return -1, nil, true
}

func msMergeToks(toks []Token) []Token {
	comments := []Token{}
	strTok := &Token{Type: TString, Pos: toks[0].Pos}
	stringCount := 0
	for i := range toks {
		tok := &toks[i]
		switch tok.Type {
		case TString:
			stringCount++
			if len(strTok.Bytes) != 0 {
				strTok.Bytes = append(strTok.Bytes, '\n')
				strTok.Type = TMString
			}
			strTok.Bytes = append(strTok.Bytes, tok.Bytes...)
		case TComment, TLineComment:
			comments = append(comments, *tok)
		}
	}
	// Ensure we have exactly N TLineComment tokens (one per string line)
	// If we have fewer, pad with empty comment tokens
	// Use the last comment's position or the string token's position as fallback
	var lastPos *Pos
	if len(comments) > 0 {
		lastPos = comments[len(comments)-1].Pos
	} else if strTok.Pos != nil {
		lastPos = strTok.Pos
	}
	for len(comments) < stringCount {
		comments = append(comments, Token{
			Type:  TLineComment,
			Pos:   lastPos,
			Bytes: []byte{},
		})
	}
	// If we have more comments than strings, something went wrong, but keep them
	return append([]Token{*strTok}, comments...)
}

func mStringOne(d []byte, start, indent int, posDoc *PosDoc, scan func(d []byte, abs int) (int, error)) ([]Token, int, error) {
	if len(d) < 2 {
		return nil, 0, NewTokenizeErr(
			fmt.Errorf("%w quoted string", ErrUnterminated), posDoc.Pos(start))
	}
	off, err := scan(d, start)
	if err != nil {
		// Return error as-is - let caller handle streaming mode conversion
		return nil, 0, err
	}
	toks := []Token{
		Token{Type: TString, Bytes: d[:off], Pos: posDoc.Pos(start)}}
	return toks, off, nil
}
