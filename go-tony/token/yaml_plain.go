package token

import (
	"unicode/utf8"
)

// yamlPlain scans a plain (unquoted) YAML scalar and answers its length.
//
// See yamlPlainRun: a scan which reaches the end of the data has not necessarily
// reached the end of the scalar, and only the caller knows whether more can come.
func yamlPlain(d []byte, ts *tkState, off int, pd *PosDoc) (int, error) {
	sz, _, err := yamlPlainRun(d, ts, off, pd, nil)
	return sz, err
}

// plainScan is how far the plain scalar beginning at absolute offset abs has been scanned:
// i is where the scan takes up, lastR and lastSz the rune before it.
type plainScan struct {
	ok     bool
	abs    int
	i      int
	lastR  rune
	lastSz int
}

// yamlPlainRun is yamlPlain, reporting also whether the scan ran off the end of
// the data rather than stopping at something which ends a plain scalar.
//
// A plain scalar ends at a delimiter, so one which runs to the end of the buffer
// may continue in the next read: read as complete, every scalar meeting a read
// boundary was chopped there. `string` came back as `str`, `true` as four
// literals which are not a boolean, and `44` as two 4s -- and a 3.6MB YAML
// document read in 4096-byte reads lost a token at every boundary, silently
// (75g1kbpdh12krs09gdn0).
//
// kept, where it is not nil, is what an earlier scan of this same scalar left when it ran
// out, and where this one leaves what it finds if it runs out in its turn: the scan takes up
// there, so a long scalar is read once however many times its buffer is refilled.
func yamlPlainRun(d []byte, ts *tkState, off int, pd *PosDoc, kept *plainScan) (int, bool, error) {
	i := 0
	n := len(d)
	ranOut := false
	var lastR rune
	lastSz := 0
	if kept != nil {
		if kept.ok && kept.abs == off && kept.i <= n {
			i, lastR, lastSz = kept.i, kept.lastR, kept.lastSz
		}
		*kept = plainScan{}
	}
	lnIndent := ts.lnIndent
	if ts.kvSep {
		lnIndent += 2
	}
	lnIndent += 2 * ts.bElt
	inBrkts := ts.cb > 0 || ts.sb > 0
	// fmt.Printf("yaml plain: brkts=%t kvSep=%t lnIndent=%d\n", inBrkts, ts.kvSep, lnIndent)
	// The scan as it stood before the rune in hand: where a later one takes up if that rune
	// is the one this scan runs out on.
	pi, pR, pSz := i, lastR, lastSz
	// cut is the scan as it stood before a rune the data ends within, if it does.
	var cut *plainScan
	for i < n {
		pi, pR, pSz = i, lastR, lastSz
		// fmt.Printf("\tyaml plain: (last %q) `%s...`\n", string(lastR), d[i:min(i+10, n)])
		r, sz := utf8.DecodeRune(d[i:])
		if r == utf8.RuneError && cut == nil && !utf8.FullRune(d[i:]) {
			cut = &plainScan{ok: true, abs: off, i: pi, lastR: pR, lastSz: pSz}
		}
		i += sz
		//fmt.Printf("yplain %q %d/%d\n", string(r), i, n)
		switch r {
		case ' ', '\t':
			if lastR == ':' {
				i -= 2
				goto done
			}
		case '#':
			if lastR == ' ' || i == 0 {
				i -= (sz + lastSz)
				goto done
			}
		case '[', ']', '{', '}', ',':
			if inBrkts {
				i--
				goto done
			}
		case '?', '-':
			for j := i - 1; j >= 0; j-- {
				if d[j] == '\n' {
					i = max(0, j-1)
					if i <= lnIndent {
						goto done
					}
				}
				if d[j] == ' ' {
					continue
				}
				break
			}
			if i != 1 {
				continue
			}
			if len(d) == 1 {
				return 0, false, ErrYAMLPlain
			}
			switch d[1] {
			case ' ', '\t', '\r', '\n':
				return 0, false, ErrYAMLPlain
			}

		case '\n':
			if lastR == ':' {
				i -= 2
				goto done
			}
			pd.nl(i + off - 1)
			if inBrkts {
				goto done
			}
			if lnIndent == 0 {
				continue
			}
			j := i
			// fmt.Printf("\t\ti=%d j=%d off=%d\n", i, j, off)
			for j < n {
				if d[j] != ' ' {
					break
				}
				j++
			}
			if j == n {
				// The indent of the next line is not all here, so whether the
				// scalar continues onto it cannot be told: a folded scalar --
				// `pre\n  hello\n  post` is one value -- was cut off at the
				// boundary and the rest read as separate tokens.
				ranOut = true
				i--
				if kept != nil {
					// Taken up at this newline, with the indent after it in hand.
					*kept = plainScan{ok: true, abs: off, i: pi, lastR: pR, lastSz: pSz}
				}
				goto done
			}

			// fmt.Printf("\t\ti=%d j=%d off=%d\n", i, j, off)

			if j-i < lnIndent-1 {
				i--
				goto done
			}
			// fmt.Printf("\t\t\ti=%d j=%d off=%d `%s`\n", i, j, off, d[i-1:j])
			i = j

		// "reserved" etc
		case '@', '`', '%', '!':
			if i == 1 {
				i--
				goto done
			}

		default:
			if printable(r) {
				switch r {
				case 0xfeff, '\r':
					i--
					goto done
				}
			} else {
				i--
				goto done
			}
		}
		lastR = r
		lastSz = sz
	}
	// Fallen out of the loop rather than jumped out of it: the data ended before
	// anything that ends a plain scalar did.  `goto done` skips this.
	ranOut = true
	if kept != nil {
		*kept = plainScan{ok: true, abs: off, i: i, lastR: lastR, lastSz: lastSz}
		if cut != nil {
			// The data ended within a rune, whose bytes were read as bad ones and
			// passed: the rune whole may be one that ends the scalar, so it is read
			// again from its first byte.
			*kept = *cut
		}
	}
done:
	if i <= 0 {
		return 0, ranOut, ErrYAMLPlain
	}
	j := i - 1
	for j >= 0 {
		switch d[j] {
		case ' ', '\t', '\v', '\r':
			j--
		default:
			goto doneTrim

		}
	}
doneTrim:
	i = j + 1
	return i, ranOut, nil
}

// either return a Literal or String,
// with preference for Literal when
// it fits.
func yamlPlainToken(d []byte, pos *Pos) *Token {
	folded := make([]byte, 0, len(d))
	//fmt.Printf("yplain token\n")
	lastNL := false
	mLastNL := false
	chomp := false
	for i, c := range d {
		//fmt.Printf("\t%d: %q\n", i, string(c))
		lastNL = i != 0 && d[i-1] == '\n'
		switch c {
		case '\n':
			if lastNL {
				folded = append(folded, c)
				mLastNL = true
			}
		case ' ', '\t', '\r', '\b':
			if lastNL && !mLastNL {
				chomp = true
			} else if !chomp {
				folded = append(folded, ' ')
			}
		default:
			mLastNL = false
			if chomp {
				folded = append(folded, ' ')
			}
			chomp = false
			folded = append(folded, c)
		}
	}
	n := len(folded) - 1
	for n >= 0 {
		switch folded[n] {
		case ' ', '\t', '\r', '\v':
		default:
			goto chompEnd
		}
		n--
	}
chompEnd:
	n++
	//
	return litOrString(folded[:n], pos)
}

func printable(r rune) bool {
	switch r {
	case '\t', '\r', '\n':
		return true
	}
	switch {
	case 0x20 <= r && r <= 0x7e:
		return true
	case 0xa0 <= r && r <= 0xd7ff:
		return true
	case 0xe000 <= r && r <= 0xfffd:
		return true
	case 0x010000 <= r && r <= 0x10FFFF:
		return true
	case r == 0x85:
		return true
	}
	return false
}
