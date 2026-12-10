package token

import (
	"errors"
	"fmt"
	"io"
)

// mLitStreaming is a streaming-aware version of mLit that can return io.EOF
// when it needs more buffer to determine if a multiline literal is terminated.
//
// kept is what an earlier scan of this same literal found before it ran out of buffer, and
// where this one leaves what it finds: how far into the literal's lines every line is whole.
// The scan takes up there, so each line is read once however often the literal is asked for
// again.
func mLitStreaming(d []byte, indent int, posDoc *PosDoc, off int, kept *mLitScan) (int, error) {
	if len(d) < 2 {
		return 0, io.EOF // Need more buffer to determine if unterminated
	}
	if d[0] != '|' {
		return 0, fmt.Errorf("unexpected %q", string(d[0]))
	}
	// The opening line reads the same way here as it does in mLit; what differs is
	// that running out of buffer before its newline asks for more rather than
	// being unterminated.
	format, start, nl, _, bad := openLine(d)
	switch {
	case bad == len(d):
		return 0, io.EOF
	case bad >= 0:
		return 0, UnexpectedErr(string(d[bad]), posDoc.Pos(off+bad))
	}
	posDoc.nl(off + nl)
	from := 0
	if kept != nil && kept.ok && kept.abs == off && kept.lines <= len(d)-start {
		from = kept.lines
	}
	rest, whole, err := scanLinesStreaming(d[start:], posDoc, off+start, indent, format, from)
	if kept != nil {
		*kept = mLitScan{ok: err == io.EOF, abs: off, lines: whole}
	}
	if err != nil {
		return 0, err
	}
	return start + rest, nil
}

// mLitScan is how far the lines of the multiline literal beginning at absolute offset abs
// have been scanned: lines is the offset, from the first of them, up to which every line is
// whole, its newline with it.
type mLitScan struct {
	ok    bool
	abs   int
	lines int
}

// scanLinesStreaming is a streaming-aware version of scanLines that returns io.EOF
// when it needs more buffer to determine if the multiline literal is terminated.
//
// The scan begins at from, up to which an earlier scan of these lines found every line whole
// (0 for a scan from the first), and answers whole, how far that is now: where the next scan
// takes up, if this one runs out.
func scanLinesStreaming(d []byte, posDoc *PosDoc, off, indent int, format byte, from int) (sz, whole int, err error) {
	i := from
	whole = from
	n := len(d)
	for i < n {
		end, lineSz, err := scanLine(d[i:], indent)
		if err != nil {
			if errors.Is(err, ErrPartialRune) {
				// The line ran out mid-rune: it continues in the next read.
				return i, whole, io.EOF
			}
			return 0, whole, err
		}
		if end {
			break
		}
		// Advance i first
		i += lineSz
		// A line the buffer ends within has no newline yet: it is read again, whole, and
		// its newline recorded then.
		if lineSz > 0 && d[i-1] == '\n' {
			posDoc.nl(i + off - 1)
			whole = i
		}
		// If we've consumed all buffer and haven't found the end, we need more buffer
		if i == n && lineSz > 0 {
			// We've scanned some bytes but haven't found the end yet - need more buffer
			return i, whole, io.EOF
		}
	}
	if i == 0 {
		// No lines scanned - check if we have any data at all
		if n == 0 {
			return 0, whole, io.EOF // Need more buffer
		}
		// We have data but couldn't scan a line - malformed. Say what indent was
		// wanted, the same as the buffered path: it is computed, not detected.
		e := fmt.Errorf("%w: its content starts at column %d and must start at %d",
			ErrMalformedMLit, readIndent(d), indent)
		return 0, whole, NewTokenizeErr(e, posDoc.Pos(off))
	}
	// Check for newline if we actually found the end
	if i > 0 && i <= len(d) && d[i-1] != '\n' {
		// If we consumed all buffer, we need more buffer
		if i == n {
			return i, whole, io.EOF
		}
		return 0, whole, NewTokenizeErr(ErrMalformedMLit, posDoc.Pos(off+i))
	}
	if format != MLitKeep {
		return i, whole, nil
	}
	trailing := i
	trailIndent := 0
	for trailing < n {
		c := d[trailing]
		trailing++
		switch c {
		case '\r':
		case '\n':
			posDoc.nl(off + trailing - 1)
			i = trailing - 1
			trailIndent = 0
		case ' ':
			trailIndent++
			if trailIndent > indent {
				e := fmt.Errorf("%w: indent %d > %d", ErrMalformedMLit,
					trailIndent, indent)
				return 0, whole, NewTokenizeErr(e, posDoc.Pos(off+i))
			}
		default:
			goto done
		}
	}
	// If we consumed all buffer while scanning trailing whitespace, we need more buffer
	if trailing == n && format == MLitKeep {
		return i, whole, io.EOF
	}
done:
	return i, whole, nil
}
