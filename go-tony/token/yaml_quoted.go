package token

import (
	"errors"
	"fmt"
	"strconv"
	"unicode"
	"unicode/utf8"
)

func YAMLQuotedString(d []byte, pos *Pos) (*Token, int, error) {
	tok, off, _, err := yamlQuotedFrom(d, pos, &yamlQuotedScan{})
	return tok, off, err
}

// yamlQuotedScan is how far the YAML quoted string beginning at absolute offset abs has been
// scanned: i is where the scan takes up, out the value read so far, and esc and lead the
// state it stood in there. The zero value is a scan not begun.
type yamlQuotedScan struct {
	ok   bool
	abs  int
	i    int
	out  []byte
	esc  bool
	lead int
}

// yamlQuotedFrom is YAMLQuotedString taken up where an earlier scan of the same string, with
// less of it in hand, stopped: st is what that scan left, and where this one leaves what it
// finds if it runs out of d in its turn (ErrUnterminated, ErrPartialRune, or ranOut). A
// string is read once however many times its buffer is refilled.
//
// ranOut says a single-quoted string was ended by a quote which is the last byte of d: with
// more data to come that quote may be the first of a doubled one, and only the caller knows
// whether more can come.
func yamlQuotedFrom(d []byte, pos *Pos, st *yamlQuotedScan) (tok *Token, off int, ranOut bool, err error) {
	if len(d) == 0 {
		return nil, -1, false, errors.New("invalid")
	}
	quoteChar := rune(d[0])
	switch quoteChar {
	case '\'':
		return yamlSingleQuoted(d, pos, st)
	case '"':
		tok, off, err = yamlDoubleQuoted(d, pos, st)
		return tok, off, false, err
	default:
		return nil, 0, false, errors.New("invalid")
	}
}

func yamlSingleQuoted(d []byte, pos *Pos, st *yamlQuotedScan) (*Token, int, bool, error) {
	if !st.ok || st.i > len(d) {
		*st = yamlQuotedScan{ok: true, abs: st.abs, out: []byte{}}
	}
	i := st.i
	esc := st.esc
	n := len(d)
	res := st.out
	ranOut := false
Loop:
	for i < n {
		c := d[i]
		i++
		switch c {
		case '\'':
			if i == 1 {
				continue Loop
			}
			if i == 2 {
				esc = true
				goto done
			}

			if esc {
				res = append(res, c)
			}
			esc = !esc
		default:
			if esc {
				i--
				goto done
			}
			res = append(res, c)
		}
	}
	// Fallen out of the loop: d ended. On a quote (esc), the string ends here unless the
	// next byte, not yet in hand, doubles it: a later scan takes up at that quote.
	if esc {
		ranOut = true
		st.i, st.esc, st.out = n-1, false, res
	} else {
		st.i, st.esc, st.out = n, false, res
	}
done:
	if !esc {
		return nil, 0, false, fmt.Errorf("%w '", ErrUnterminated)
	}
	return litOrString(res, pos), i, ranOut, nil
}

func yamlDoubleQuoted(d []byte, pos *Pos, st *yamlQuotedScan) (*Token, int, error) {
	if !st.ok || st.i > len(d) {
		*st = yamlQuotedScan{ok: true, abs: st.abs, i: 1, out: []byte{'"'}, lead: -1}
	}
	i := st.i
	n := len(d)
	dst := st.out
	esc := st.esc
	leadingWhite := st.lead
	for i < n {
		// Where a later scan takes up if this rune, or the escape it ends, is not all here.
		*st = yamlQuotedScan{ok: true, abs: st.abs, i: i, out: dst, esc: esc, lead: leadingWhite}
		r, sz := utf8.DecodeRune(d[i:])
		i += sz
		switch r {
		case utf8.RuneError:
			return nil, 0, badRune(d[i-sz:])
		case '\r':
			if i > n-1 || d[i+1] != '\n' {
				return nil, 0, ErrYAMLDoubleQuote
			}
			fallthrough
		case '\n':
			if esc {
				leadingWhite = 0
				esc = false
				continue
			}
			esc = false
			if leadingWhite == -1 {
				dst = append(dst, ' ')
				continue
			}
			dst = append(dst, '\n')
			leadingWhite = 0
		case '\\':
			if esc {
				dst = append(dst, '\\', '\\')
				esc = false
				continue
			}
			esc = true
			if leadingWhite != -1 {
				leadingWhite = -1
				continue
			}
		case '"':
			if esc {
				dst = append(dst, '\\', '"')
				esc = false
				continue
			}
			leadingWhite = -1
			dst = append(dst, '"')
			goto done
		default:
			if !esc && leadingWhite == -1 {
				dst = utf8.AppendRune(dst, r)
				continue
			}
			if leadingWhite != -1 {
				if unicode.IsSpace(r) {
					leadingWhite++
					esc = false
					continue
				}
				if leadingWhite == 0 {
					return nil, 0, ErrYAMLDoubleQuote
				}
				leadingWhite = -1
			}
			if !esc {
				dst = utf8.AppendRune(dst, r)
				continue
			}
			esc = false
			switch r {
			case 'n':
				dst = append(dst, '\n')
			case 't':
				dst = append(dst, '\t')
			case 'f':
				dst = append(dst, '\f')
			case 'b':
				dst = append(dst, '\b')
			case 'r':
				dst = append(dst, '\r')
			case 'x', 'u', 'U':
				// A YAML \x, \u or \U escape is a code point in 2, 4 or 8 hex
				// digits. These read the rune from the OUTPUT buffer, never
				// stepped over the digits, and \x ran hex.Encode into a
				// one-byte buffer: `"\u00e9"` panicked with an index out of
				// range, and with a longer prefix decoded to garbage instead.
				width := map[rune]int{'x': 2, 'u': 4, 'U': 8}[r]
				if i+width >= n {
					// The digits, or the quote which must follow them, are past the end
					// of d. If what is here is good so far the string is unterminated,
					// which a caller with more data coming reads as "ask again": answered
					// as a bad escape, an escape which met a read boundary failed a
					// document that was good.
					if !allHex(d[i:min(i+width, n)]) {
						return nil, 0, ErrBadEscape
					}
					return nil, 0, fmt.Errorf(`%w "`, ErrUnterminated)
				}
				if !allHex(d[i : i+width]) {
					return nil, 0, ErrBadEscape
				}
				cp, err := strconv.ParseUint(string(d[i:i+width]), 16, 32)
				if err != nil || !utf8.ValidRune(rune(cp)) {
					return nil, 0, ErrBadEscape
				}
				dst = utf8.AppendRune(dst, rune(cp))
				i += width
			case 'N':
				dst = utf8.AppendRune(dst, '\u0085') // next line
			case 'L':
				dst = utf8.AppendRune(dst, '\u2028') // line separator
			case 'P':
				dst = utf8.AppendRune(dst, '\u2029') // paragraph separator
			case ' ':
				dst = append(dst, ' ')
			default:
				return nil, 0, ErrYAMLDoubleQuote
			}
		}
	}
	// The closing quote is the only way out of the loop above, so falling out of
	// it means there was none: unterminated, which the streaming tokenizer reads
	// as "the quote may be in the next read" and a whole document reads as the
	// error it is.  Returned as a complete string, `a: "no closing quote` was
	// accepted with the rest of the line as its value (75g1kbpdh12krs09gdn0).
	*st = yamlQuotedScan{ok: true, abs: st.abs, i: i, out: dst, esc: esc, lead: leadingWhite}
	return nil, 0, fmt.Errorf(`%w "`, ErrUnterminated)
done:
	return &Token{Type: TString, Pos: pos, Bytes: dst}, i, nil
}
