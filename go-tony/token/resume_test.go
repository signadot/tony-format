package token

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

// A SCAN TAKEN UP WHERE AN EARLIER ONE STOPPED ANSWERS AS A SCAN FROM THE QUOTE DOES. Each
// string is cut at every length, the head scanned, and, where the head ran out (it is
// unterminated, or ends within a rune), the whole scanned from where the head's scan says
// to take up: the answer is the whole string's own, a string that is good and one that is
// not alike.
func TestAQuotedScanResumedAnswersAsOneFromTheQuote(t *testing.T) {
	for _, s := range []string{
		`"plain"`,
		`'single ''quoted'' — é'`,
		`"runes — é → ✓ 𝄞 end"`,
		`"escapes \n \" \\ \/ \t \u00e9 \\\" \\\\ end"`,
		`"\u00e9\u2014\ud834\udd1e"`,
		`"a backslash at the end \\"`,
		`"bad escape \q here"`,
		`"bad unicode \u00zz here"`,
		"\"a control \x01 here\"",
		"\"bad utf8 \xff here\"",
		`"unterminated \u00e`,
		`"unterminated — é`,
		`"good" and more after it "x"`,
	} {
		d := []byte(s)
		wantN, wantErr := bsEscQuoted(d)
		for cut := 1; cut < len(d); cut++ {
			_, at, esc, err := bsEscQuotedFrom(d[:cut], 1, false)
			if !errors.Is(err, ErrUnterminated) && !errors.Is(err, ErrPartialRune) {
				continue // the head answered for itself: nothing is taken up
			}
			if at < 1 || at > cut {
				t.Fatalf("%s cut at %d: taken up at %d", s, cut, at)
			}
			n, _, _, err := bsEscQuotedFrom(d, at, esc)
			if n != wantN || !errors.Is(err, wantErr) && err != wantErr {
				t.Errorf("%s cut at %d, taken up at %d (escaped %v): %d %v, want %d %v", s, cut, at, esc, n, err, wantN, wantErr)
			}
		}
	}
}

// WHAT A SCAN FOUND IS NOT LOOKED AT AGAIN. A tokenizer still waiting on data is given the
// head of a string, and then the whole of it with a byte of the head changed to one no
// string may hold: the second scan answers the string good, having begun past it. One
// that is found whole answers its length without a look at any of it.
func TestAStringStillArrivingIsScannedOnce(t *testing.T) {
	tk := NewTokenSource(strings.NewReader("")).tokenizer
	s := []byte(`"` + strings.Repeat("abcdefgh", 1000) + `\n — end"`)
	const abs = 77
	head := s[:5000]
	if _, err := tk.scanQuoted(head, abs); !errors.Is(err, ErrUnterminated) {
		t.Fatalf("the head: %v, want unterminated", err)
	}
	if got := tk.resumes.quoted; !got.ok || got.abs != abs || got.done || got.at != len(head) {
		t.Fatalf("after the head the scan stands at %+v, want %d", got, len(head))
	}
	spoiled := append([]byte(nil), s...)
	spoiled[100] = 0x01
	if _, err := bsEscQuoted(spoiled); err == nil {
		t.Fatal("the spoiled string scans good from its quote: the test proves nothing")
	}
	n, err := tk.scanQuoted(spoiled, abs)
	if err != nil || n != len(s) {
		t.Fatalf("the whole, its head spoiled: %d %v, want %d and no error: the head was scanned again", n, err, len(s))
	}
	spoiled[len(s)-3] = 0x01
	if n, err := tk.scanQuoted(spoiled, abs); err != nil || n != len(s) {
		t.Errorf("found whole, then spoiled: %d %v, want %d: it was scanned again", n, err, len(s))
	}
	// Another string, at another offset, is its own.
	if _, err := tk.scanQuoted(spoiled, abs+1); err == nil {
		t.Error("a string at another offset was answered from this one's scan")
	}

	// With no data still to come there is nothing to keep, and nothing is.
	whole := NewTokenizer(nil)
	if _, err := whole.scanQuoted(head, abs); !errors.Is(err, ErrUnterminated) || whole.resumes.quoted.ok {
		t.Errorf("no reader: %v, kept %+v", err, whole.resumes.quoted)
	}
}

// NOTHING IS KEPT ONCE A TOKEN IS READ: what a tokenizer remembers of its scans is of the
// token it waits on, so a long document does not grow it.
func TestScansAreDroppedWithTheirToken(t *testing.T) {
	doc := `["` + strings.Repeat("a", 20000) + `", "` + strings.Repeat("b", 20000) + `"]` + "\n" +
		"s:\n" + `  "` + strings.Repeat("c", 9000) + `"` + "\n" + `  "` + strings.Repeat("d", 9000) + `"` + "\n" +
		"l: |\n" + strings.Repeat("  "+strings.Repeat("e", 100)+"\n", 200) + "after: 1\n"
	src := NewTokenSource(&boundaryReader{d: []byte(doc), n: 4096})
	for {
		_, err := src.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if r := src.tokenizer.resumes; r.quoted.ok || r.mstr.ok || r.mlit.ok || r.yaml.ok || r.plain.ok || r.tag.ok {
			t.Fatalf("scans kept after a token was read: %+v", r)
		}
	}
}

// A STRING OF SEVERAL LINES reads alike from every reader, each of its strings long enough
// to span refills: the lines already whole are answered from what was found of them while
// the last still arrives.
func TestAMultilineStringReadsAlikeFromEveryReader(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("k:\n")
	for i := 0; i < 40; i++ {
		sb.WriteString(`  "` + strings.Repeat(`line — é \" `, 700+i) + `\n"` + "\n")
	}
	sb.WriteString("after: 1\n")
	d := []byte(sb.String())
	want := refillTokens(t, bytes.NewReader(d))
	strs := 0
	for _, tk := range want {
		if tk.Type == TMString || tk.Type == TString {
			strs++
		}
	}
	if strs == 0 {
		t.Fatalf("the document holds no string token: %v", want[:min(len(want), 8)])
	}
	for name, r := range map[string]io.Reader{
		"cap4096": &boundaryReader{d: d, n: 4096},
		"cap4093": &boundaryReader{d: d, n: 4093},
		"cap257":  &boundaryReader{d: d, n: 257},
	} {
		t.Run(name, func(t *testing.T) { sameTokens(t, refillTokens(t, r), want) })
	}
}

func benchMultilineString() []byte {
	var sb strings.Builder
	sb.WriteString("k:\n")
	line := `  "` + strings.Repeat("abcdefghijklmno ", 6) + `\n"` + "\n"
	for sb.Len() < benchRefillSize {
		sb.WriteString(line)
	}
	return []byte(sb.String())
}

func benchMultilineLiteral() []byte {
	var sb strings.Builder
	sb.WriteString("k: |\n")
	line := "  " + strings.Repeat("abcdefghijklmno ", 6) + "\n"
	for sb.Len() < benchRefillSize {
		sb.WriteString(line)
	}
	return []byte(sb.String())
}

func BenchmarkTokenSource_MultilineString_BytesReader(b *testing.B) {
	benchRefill(b, benchMultilineString(), benchBytesReader)
}

func BenchmarkTokenSource_MultilineString_Capped4K(b *testing.B) {
	benchRefill(b, benchMultilineString(), benchCappedReader)
}

func BenchmarkTokenSource_MultilineLiteral_BytesReader(b *testing.B) {
	benchRefill(b, benchMultilineLiteral(), benchBytesReader)
}

func BenchmarkTokenSource_MultilineLiteral_Capped4K(b *testing.B) {
	benchRefill(b, benchMultilineLiteral(), benchCappedReader)
}

// lineCols reads every token of r and answers the line and column of each, asked as the
// token is handed out.
func lineCols(t *testing.T, r io.Reader) [][2]int {
	t.Helper()
	src := NewTokenSource(r)
	var got [][2]int
	for {
		toks, err := src.Read()
		if err == io.EOF {
			return got
		}
		if err != nil {
			t.Fatalf("stream Read: %v", err)
		}
		for _, tk := range toks {
			if tk.Pos == nil {
				got = append(got, [2]int{-1, -1})
				continue
			}
			l, c := tk.Pos.LineCol()
			got = append(got, [2]int{l, c})
		}
	}
}

// multilineDoc is a block document with a string of several lines and a literal of several
// lines, each long enough to span many refills, and fields after each.
func multilineDoc() []byte {
	var sb strings.Builder
	sb.WriteString("k:\n")
	for i := 0; i < 40; i++ {
		sb.WriteString(`  "` + strings.Repeat(`line — é \" `, 700+i) + `\n"` + "\n")
	}
	sb.WriteString("between: 1\nl: |\n")
	for i := 0; i < 3000; i++ {
		sb.WriteString("  " + strings.Repeat("lit — é ", 9+i%5) + "\n")
	}
	sb.WriteString("after: [1, 2]\n")
	return []byte(sb.String())
}

// A MULTILINE LITERAL, AND WHERE EVERY TOKEN IS, read alike from every reader: the tokens,
// and the line and column of each, do not depend on where the reads fell. A scan read again
// from its start recorded its newlines again, so a token after a string or literal that
// spanned refills stood at a line it was not on.
func TestMultilineTokensAndTheirLinesReadAlikeFromEveryReader(t *testing.T) {
	d := multilineDoc()
	want := refillTokens(t, bytes.NewReader(d))
	lits := 0
	for _, tk := range want {
		if tk.Type == TMLit {
			lits++
		}
	}
	if lits != 1 {
		t.Fatalf("the document holds %d literals, want 1", lits)
	}
	wantAt := lineCols(t, bytes.NewReader(d))
	// Against the document itself: the last token is on the last line.
	if last, lines := wantAt[len(wantAt)-1][0], bytes.Count(d, []byte("\n")); last < lines-2 {
		t.Fatalf("read whole, the last token is on line %d of %d", last, lines)
	}
	for name, mk := range map[string]func() io.Reader{
		"cap4096": func() io.Reader { return &boundaryReader{d: d, n: 4096} },
		"cap4093": func() io.Reader { return &boundaryReader{d: d, n: 4093} },
		"cap257":  func() io.Reader { return &boundaryReader{d: d, n: 257} },
	} {
		t.Run(name, func(t *testing.T) {
			sameTokens(t, refillTokens(t, mk()), want)
			gotAt := lineCols(t, mk())
			for i := range wantAt {
				if gotAt[i] != wantAt[i] {
					t.Fatalf("token %d (%s) is at line %d column %d, want line %d column %d",
						i, want[i].Type, gotAt[i][0], gotAt[i][1], wantAt[i][0], wantAt[i][1])
				}
			}
		})
	}
}

// THE LINES OF A STRING OR A LITERAL STILL ARRIVING ARE READ ONCE. Each is given its head,
// which runs out, and then the whole with a byte of the head changed to one that would
// refuse it: the second scan answers it good, having begun past what the first found.
func TestTheLinesOfAStringStillArrivingAreReadOnce(t *testing.T) {
	scan := func(d []byte, _ int) (int, error) { return bsEscQuoted(d) }
	var sb strings.Builder
	for i := 0; i < 50; i++ {
		sb.WriteString(`"` + strings.Repeat("abcdefgh", 20) + `\n"` + "\n")
	}
	whole := []byte(sb.String() + "next: 1\n")
	head := whole[:len(whole)/2]
	var kept mStringScan
	if _, _, err := mString(head, 0, 0, &PosDoc{}, true, scan, &kept); !errors.Is(err, ErrUnterminated) {
		t.Fatalf("the head: %v, want unterminated", err)
	}
	if !kept.ok || kept.i < len(head)/2 || len(kept.toks) == 0 {
		t.Fatalf("after the head, kept %+v", kept)
	}
	spoiled := append([]byte(nil), whole...)
	spoiled[10] = 0x01
	if _, _, err := mString(spoiled, 0, 0, &PosDoc{}, true, scan, nil); err == nil {
		t.Fatal("the spoiled string scans good from its start: the test proves nothing")
	}
	toks, off, err := mString(spoiled, 0, 0, &PosDoc{}, true, scan, &kept)
	wantToks, wantOff, wantErr := mString(whole, 0, 0, &PosDoc{}, true, scan, nil)
	if err != nil || wantErr != nil || off != wantOff || len(toks) != len(wantToks) {
		t.Fatalf("the whole, its head spoiled: %d tokens to %d, %v; want %d to %d, %v", len(toks), off, err, len(wantToks), wantOff, wantErr)
	}

	// And a literal.
	lit := []byte("|\n" + strings.Repeat("  "+strings.Repeat("abcdefgh", 20)+"\n", 50) + "next: 1\n")
	var keptLit mLitScan
	if _, err := mLitStreaming(lit[:len(lit)/2], 2, &PosDoc{}, 0, &keptLit); err != io.EOF {
		t.Fatalf("the literal's head: %v, want io.EOF", err)
	}
	if !keptLit.ok || keptLit.lines < len(lit)/4 {
		t.Fatalf("after the literal's head, kept %+v", keptLit)
	}
	spoiledLit := append([]byte(nil), lit...)
	spoiledLit[10] = 0xff // no rune: a line holding it is refused
	if _, err := mLitStreaming(spoiledLit, 2, &PosDoc{}, 0, nil); err == nil {
		t.Fatal("the spoiled literal scans good from its start: the test proves nothing")
	}
	n, err := mLitStreaming(spoiledLit, 2, &PosDoc{}, 0, &keptLit)
	wantN, wantErr := mLitStreaming(lit, 2, &PosDoc{}, 0, nil)
	if err != nil || wantErr != nil || n != wantN {
		t.Fatalf("the literal whole, its head spoiled: %d %v, want %d %v", n, err, wantN, wantErr)
	}
	// What is kept is of one literal: at another offset it is not used.
	keptLit = mLitScan{ok: true, abs: 5, lines: 400}
	if _, err := mLitStreaming(spoiledLit, 2, &PosDoc{}, 0, &keptLit); err == nil {
		t.Error("a literal at another offset was answered from this one's scan")
	}
}

// tokensWith is refillTokens with options.
func tokensWith(t *testing.T, r io.Reader, opts ...TokenOpt) []Token {
	t.Helper()
	src := NewTokenSource(r, opts...)
	var got []Token
	for {
		toks, err := src.Read()
		if err == io.EOF {
			if k := src.tokenizer.resumes; k.quoted.ok || k.mstr.ok || k.mlit.ok || k.yaml.ok || k.plain.ok || k.tag.ok {
				t.Fatalf("scans kept at the end of the stream: %+v", k)
			}
			return got
		}
		if err != nil {
			t.Fatalf("stream Read: %v", err)
		}
		for _, tk := range toks {
			tk.Bytes = append([]byte(nil), tk.Bytes...)
			got = append(got, tk)
		}
	}
}

// YAML'S QUOTED STRINGS AND PLAIN SCALARS, AND TAGS, each long enough to span many refills,
// read alike from every reader: with escapes (the \u and \x kinds among them), doubled
// quotes, multi-byte runes and folded lines laid across the refill edges.
func TestLongYAMLScalarsAndTagsReadAlikeFromEveryReader(t *testing.T) {
	dq := strings.Repeat(`a — é \" \\ \n é \x41 \U0001D11E z `, 6000)
	sq := strings.Repeat(`it''s — a → b '' `, 12000)
	plain := strings.Repeat("plain — words → here ", 9000)
	folded := strings.Repeat("folded words\n  ", 9000) + "end"
	tag := "!" + strings.Repeat("tag-é(a,b[0]).", 9000) + "x"
	docs := map[string]struct {
		doc  string
		opts []TokenOpt
	}{
		"yaml-double": {`k: "` + dq + `"` + "\nafter: 1\n", []TokenOpt{TokenYAML()}},
		"yaml-single": {`k: '` + sq + `'` + "\nafter: 1\n", []TokenOpt{TokenYAML()}},
		"yaml-flow":   {`[ "` + dq + `", '` + sq + `', "s" ]` + "\n", []TokenOpt{TokenYAML()}},
		"yaml-plain":  {"k: " + plain + "\nafter: 1\n", []TokenOpt{TokenYAML()}},
		"yaml-folded": {"k: " + folded + "\nafter: 1\n", []TokenOpt{TokenYAML()}},
		"yaml-tag":    {"k: " + tag + " v\nafter: 1\n", []TokenOpt{TokenYAML()}},
		"tony-tag":    {"k: " + tag + " v\nafter: 1\n", nil},
	}
	// The single-quoted string ends on a quote at every offset of a refill edge, and a
	// doubled quote straddles one.
	for pad := 0; pad < 4; pad++ {
		docs[fmt.Sprintf("yaml-single-edge%d", pad)] = struct {
			doc  string
			opts []TokenOpt
		}{`'` + strings.Repeat("p", 4092+pad) + `''q'` + "\n" + `'` + strings.Repeat("r", 4093+pad) + `'` + "\n", []TokenOpt{TokenYAML()}}
	}
	for name, c := range docs {
		d := []byte(c.doc)
		t.Run(name, func(t *testing.T) {
			want, err := Tokenize(nil, d, c.opts...)
			if err != nil {
				t.Fatalf("the document whole: %v", err)
			}
			long := 0
			for _, tk := range want {
				if len(tk.Bytes) > 4000 {
					long++
				}
			}
			if long == 0 {
				t.Fatal("the document holds no long token: the test proves nothing")
			}
			whole := tokensWith(t, bytes.NewReader(d), c.opts...)
			for _, n := range []int{4096, 4093, 257, 65536} {
				got := tokensWith(t, &boundaryReader{d: d, n: n}, c.opts...)
				if len(got) != len(whole) {
					t.Fatalf("cap %d: %d tokens, want %d", n, len(got), len(whole))
				}
				for i := range whole {
					if got[i].Type != whole[i].Type || !bytes.Equal(got[i].Bytes, whole[i].Bytes) {
						t.Fatalf("cap %d: token %d is %s (%d bytes), want %s (%d bytes), first difference at %d",
							n, i, got[i].Type, len(got[i].Bytes), whole[i].Type, len(whole[i].Bytes), firstDiff(got[i].Bytes, whole[i].Bytes))
					}
				}
			}
			// And the streamed long tokens are the ones the document read whole holds.
			for _, w := range want {
				if len(w.Bytes) <= 4000 {
					continue
				}
				found := false
				for _, g := range whole {
					if g.Type == w.Type && bytes.Equal(g.Bytes, w.Bytes) {
						found = true
					}
				}
				if !found {
					t.Errorf("the %s of %d bytes read whole is not among the streamed tokens", w.Type, len(w.Bytes))
				}
			}
		})
	}
}

func benchRefillWith(b *testing.B, d []byte, mk func(d []byte) io.Reader, opts ...TokenOpt) {
	b.SetBytes(int64(len(d)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		src := NewTokenSource(mk(d), opts...)
		for {
			_, err := src.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
		}
	}
}

func benchYAMLDouble() []byte {
	return []byte(`k: "` + strings.Repeat("abcdefghijklmno ", benchRefillSize/16) + `"` + "\n")
}
func benchYAMLSingle() []byte {
	return []byte(`k: '` + strings.Repeat("abcdefghijklmno ", benchRefillSize/16) + `'` + "\n")
}
func benchYAMLPlain() []byte {
	return []byte(`k: ` + strings.Repeat("abcdefghijklmno ", benchRefillSize/16) + "\n")
}
func benchTag() []byte {
	return []byte(`k: !` + strings.Repeat("abcdefghijklmno.", benchRefillSize/16) + " v\n")
}

func BenchmarkTokenSource_YAMLDouble_BytesReader(b *testing.B) {
	benchRefillWith(b, benchYAMLDouble(), benchBytesReader, TokenYAML())
}
func BenchmarkTokenSource_YAMLDouble_Capped4K(b *testing.B) {
	benchRefillWith(b, benchYAMLDouble(), benchCappedReader, TokenYAML())
}
func BenchmarkTokenSource_YAMLSingle_BytesReader(b *testing.B) {
	benchRefillWith(b, benchYAMLSingle(), benchBytesReader, TokenYAML())
}
func BenchmarkTokenSource_YAMLSingle_Capped4K(b *testing.B) {
	benchRefillWith(b, benchYAMLSingle(), benchCappedReader, TokenYAML())
}
func BenchmarkTokenSource_YAMLPlain_BytesReader(b *testing.B) {
	benchRefillWith(b, benchYAMLPlain(), benchBytesReader, TokenYAML())
}
func BenchmarkTokenSource_YAMLPlain_Capped4K(b *testing.B) {
	benchRefillWith(b, benchYAMLPlain(), benchCappedReader, TokenYAML())
}
func BenchmarkTokenSource_Tag_BytesReader(b *testing.B) {
	benchRefillWith(b, benchTag(), benchBytesReader)
}
func BenchmarkTokenSource_Tag_Capped4K(b *testing.B) {
	benchRefillWith(b, benchTag(), benchCappedReader)
}

// A PLAIN SCALAR IS NOT TAKEN UP WITHIN A RUNE. Some runes end a plain scalar (U+0080, the
// byte order mark), and the head of one reads as a bad rune which does not: laid across each
// refill edge, the document reads as it does whole, to the same tokens or the same refusal.
func TestAPlainScalarEndsAtARuneSplitByARefill(t *testing.T) {
	shape := func(toks []Token) string {
		var sb strings.Builder
		for _, tk := range toks {
			fmt.Fprintf(&sb, "%s/%d ", tk.Type, len(tk.Bytes))
		}
		return sb.String()
	}
	differs := 0
	for _, r := range []string{"\u0080", "\ufeff"} {
		for pad := 0; pad < 5; pad++ {
			d := []byte("k: " + strings.Repeat("p", 4089+pad) + r + "tail\nafter: 1\n")
			want, wantErr := Tokenize(nil, d, TokenYAML())
			if plain, _ := Tokenize(nil, []byte(strings.ReplaceAll(string(d), r, "x")), TokenYAML()); shape(plain) != shape(want) || wantErr != nil {
				differs++ // the rune does end the scalar: the case is the one meant
			}
			src := NewTokenSource(&boundaryReader{d: d, n: 4096}, TokenYAML())
			var got []Token
			var gotErr error
			for {
				toks, err := src.Read()
				if err != nil {
					if err != io.EOF {
						gotErr = err
					}
					break
				}
				got = append(got, toks...)
			}
			if (wantErr == nil) != (gotErr == nil) {
				t.Errorf("%q pad %d: streamed %v, whole %v", r, pad, gotErr, wantErr)
				continue
			}
			if wantErr == nil && shape(got) != shape(want) {
				t.Errorf("%q pad %d: streamed %s, whole %s", r, pad, shape(got), shape(want))
			}
		}
	}
	if differs == 0 {
		t.Fatal("neither rune ends a plain scalar: the test proves nothing")
	}
}
