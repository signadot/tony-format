package token

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// A token the buffer does not yet hold whole is scanned again from its start
// after every refill.  A refill of a fixed size therefore scans a token of n
// bytes n/size times, which is quadratic in n; a megabyte string took a third of
// a second and two megabytes over a second.  fillBuffer now asks for at least as
// much as is pending, so a reader with the bytes to give doubles the buffer and
// the token is scanned a logarithmic number of times.
//
// What a refill asks for is not what it gets.  A reader which returns less --
// a connection, mostly -- still decides how often the token is rescanned, and
// the tests here read the same documents through readers of several shapes for
// that reason: the tokens may not depend on where the reads fell.

// refillDocs are documents whose strings span many refills of the default
// buffer, with escapes and multi-byte runes laid so that some of them straddle
// every refill edge a reader below produces.
func refillDocs() map[string]string {
	// 7, 13 and 11 bytes: none divides a power of two, so the unit drifts
	// across the 4096-byte edges and across the doubling ones.
	runes := strings.Repeat("a—b→c✓", 20000)          // 3-byte runes, 260 KB
	escapes := strings.Repeat(`x\n\"\\é\t`, 20000)    // escapes, 280 KB
	mixed := strings.Repeat(`é——\"𝄞\\z`, 20000)       // 2-, 3- and 4-byte runes among escapes
	single := strings.Repeat(`it''s — a → b `, 20000) // single-quoted, '' escape
	docs := map[string]string{
		"runes":   `"` + runes + `"` + "\n",
		"escapes": `"` + escapes + `"` + "\n",
		"mixed":   `{"k": "` + mixed + `", "after": [1, "` + runes[:5000] + `", null]}` + "\n",
		"single":  `'` + single + `'` + "\n",
		"several": `["` + runes + `", "` + escapes + `", "short", "` + mixed + `"]` + "\n",
	}
	// One string for each offset of the first refill edge within a rune and
	// within an escape.
	for pad := 0; pad < 6; pad++ {
		docs[fmt.Sprintf("pad%d", pad)] = `"` + strings.Repeat("p", 4090+pad) + `—é→\"` +
			strings.Repeat("q", 4096) + `✓\\` + strings.Repeat("r", 9000) + `"` + "\n"
	}
	return docs
}

// refillTokens reads every token of r, copying each token's bytes as it is
// handed out.
func refillTokens(t *testing.T, r io.Reader) []Token {
	t.Helper()
	src := NewTokenSource(r)
	var got []Token
	for {
		toks, err := src.Read()
		if err == io.EOF {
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

func sameTokens(t *testing.T, got, want []Token) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("token count: got %d, want %d", len(got), len(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Type != w.Type || !bytes.Equal(g.Bytes, w.Bytes) {
			t.Fatalf("token %d: got %s (%d bytes), want %s (%d bytes); first difference at byte %d",
				i, g.Type, len(g.Bytes), w.Type, len(w.Bytes), firstDiff(g.Bytes, w.Bytes))
		}
		if g.Pos.I != w.Pos.I {
			t.Fatalf("token %d (%s): at offset %d, want %d", i, w.Type, g.Pos.I, w.Pos.I)
		}
	}
}

func firstDiff(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// TestTokenSource_LongStringsReadAlikeFromEveryReader asserts that a document
// of long strings yields the same tokens however its reader hands it out: whole,
// in halves of what is asked, 4096 bytes at a time, an odd number of bytes at a
// time, and -- on the short documents -- a byte at a time.
func TestTokenSource_LongStringsReadAlikeFromEveryReader(t *testing.T) {
	readers := []struct {
		name  string
		short bool // only documents short enough to read a byte at a time
		wrap  func(d []byte) io.Reader
	}{
		{"whole", false, func(d []byte) io.Reader { return &wholeReader{d: d} }},
		{"half", false, func(d []byte) io.Reader { return iotest.HalfReader(bytes.NewReader(d)) }},
		{"cap4096", false, func(d []byte) io.Reader { return &boundaryReader{d: d, n: 4096} }},
		{"cap4093", false, func(d []byte) io.Reader { return &boundaryReader{d: d, n: 4093} }},
		{"cap65536", false, func(d []byte) io.Reader { return &boundaryReader{d: d, n: 65536} }},
		{"dataErr", false, func(d []byte) io.Reader { return iotest.DataErrReader(bytes.NewReader(d)) }},
		{"oneByte", true, func(d []byte) io.Reader { return iotest.OneByteReader(bytes.NewReader(d)) }},
	}
	for name, doc := range refillDocs() {
		d := []byte(doc)
		want := refillTokens(t, bytes.NewReader(d))
		if len(want) == 0 {
			t.Fatalf("%s: no tokens", name)
		}
		// The reference is itself checked against the tokenizer given the
		// whole document, which never refills.
		whole, err := Tokenize(nil, d)
		if err != nil {
			t.Fatalf("%s: whole-buffer Tokenize: %v", name, err)
		}
		t.Run(name+"/bytesReader", func(t *testing.T) {
			sameTokens(t, trimTrailingIndent(want), trimTrailingIndent(whole))
		})
		for _, rd := range readers {
			if rd.short && len(d) > 32<<10 {
				continue
			}
			t.Run(name+"/"+rd.name, func(t *testing.T) {
				got := refillTokens(t, rd.wrap(append([]byte(nil), d...)))
				sameTokens(t, got, want)
			})
		}
	}
}

// wholeReader gives everything it has left to a Read with room for it, and
// fills the Read otherwise.
type wholeReader struct{ d []byte }

func (r *wholeReader) Read(p []byte) (int, error) {
	if len(r.d) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.d)
	r.d = r.d[n:]
	return n, nil
}

// TestTokenSource_TokensSurviveRefills asserts that the bytes of a token handed
// out are not written over by the refills which follow.  Tokens alias the
// buffer, and a refill reads into the buffer's spare capacity, so this is the
// test of that spare capacity never being under a token.
func TestTokenSource_TokensSurviveRefills(t *testing.T) {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < 3000; i++ {
		// Short and long strings in turn, so that refills of every size
		// happen with tokens outstanding.
		fmt.Fprintf(&b, `"s%d-%s", `, i, strings.Repeat("—", (i%7)*(i%11)*40))
	}
	b.WriteString(`"end"]` + "\n")
	d := []byte(b.String())

	want, err := Tokenize(nil, d)
	if err != nil {
		t.Fatalf("whole-buffer Tokenize: %v", err)
	}
	want = trimTrailingIndent(want)

	for _, rd := range []struct {
		name string
		r    io.Reader
	}{
		{"bytesReader", bytes.NewReader(d)},
		{"half", iotest.HalfReader(bytes.NewReader(d))},
		{"cap4096", &boundaryReader{d: append([]byte(nil), d...), n: 4096}},
		{"cap100", &boundaryReader{d: append([]byte(nil), d...), n: 100}},
	} {
		t.Run(rd.name, func(t *testing.T) {
			// Held, not copied: every token is compared only once the whole
			// document has been read.
			src := NewTokenSource(rd.r)
			var got []Token
			for {
				toks, err := src.Read()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("stream Read: %v", err)
				}
				got = append(got, toks...)
			}
			sameTokens(t, trimTrailingIndent(got), want)
		})
	}
}

// countingReader records the size of every Read asked of it, and fills each.
type countingReader struct {
	r     io.Reader
	asked []int
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.asked = append(c.asked, len(p))
	return c.r.Read(p)
}

// TestTokenSource_RefillsOfALongTokenAreLogarithmic guards the cost of a long
// token by counting, not by timing: each refill before the token's end is one
// more scan of it from its start, so the number of reads is the number of
// scans.  With refills of a fixed 4096 bytes a 2 MB string is read, and
// scanned, 513 times.
func TestTokenSource_RefillsOfALongTokenAreLogarithmic(t *testing.T) {
	const n = 2 << 20
	doc := `"` + strings.Repeat("a—b→c✓\\n", n/14) + `"` + "\n"
	cr := &countingReader{r: strings.NewReader(doc)}
	toks := refillTokens(t, cr)
	if len(toks) == 0 || toks[0].Type != TString || len(toks[0].Bytes) != len(doc)-1 {
		t.Fatalf("got %d tokens, want first the one string of %d bytes", len(toks), len(doc)-1)
	}

	// Doubling from 4096 reaches 2 MB in 10 reads; a few more find the end of
	// the document.  Twice that leaves room for the policy to change without
	// leaving room for a read per 4096 bytes.
	fixed := len(doc) / defaultBufferSize
	if got, limit := len(cr.asked), 24; got > limit {
		t.Errorf("%d reads for a string of %d bytes, want at most %d (a read per %d bytes is %d)",
			got, len(doc), limit, defaultBufferSize, fixed)
	}
	// No read asks for less than the floor, and what is asked for grows with
	// what is pending: once the first read is in, each read asks for at least
	// a third of all that was asked for before it.
	sum := 0
	for i, a := range cr.asked {
		if a < defaultBufferSize {
			t.Errorf("read %d asked for %d bytes, under the floor of %d", i, a, defaultBufferSize)
		}
		if sum < len(doc) && a < sum/3 {
			t.Errorf("read %d asked for %d bytes with %d already asked for", i, a, sum)
		}
		sum += a
	}
	t.Logf("%d reads, asking for %v", len(cr.asked), cr.asked)
}

// TestTokenSource_ShortTokensAreReadAFloorAtATime asserts the other side: a
// document of short tokens is not read in ever larger pieces, which would hold
// a buffer the size of the document for tokens of a few bytes.
func TestTokenSource_ShortTokensAreReadAFloorAtATime(t *testing.T) {
	doc := "[" + strings.Repeat(`"0123456789abcdef", `, 100000) + `"end"]` + "\n"
	cr := &countingReader{r: strings.NewReader(doc)}
	refillTokens(t, cr)
	for i, a := range cr.asked {
		if a > 2*defaultBufferSize {
			t.Fatalf("read %d asked for %d bytes of a document whose tokens are 20", i, a)
		}
	}
}

// One long string against the same bytes as strings of 4 KB, each from a reader
// with everything to give and from one giving 4 KB a Read.  Asking for more
// does not make a reader return more, so the long string behind the capped
// reader is the case for scans which resume where they stopped
// (Tokenizer.scanQuoted): without them it is scanned once per Read.

const benchRefillSize = 2 << 20

func benchRefillOneString() []byte {
	return []byte(`"` + strings.Repeat("abcdefghijklmno ", benchRefillSize/16) + `"` + "\n")
}

func benchRefillShortStrings() []byte {
	s := `"` + strings.Repeat("abcdefghijklmno ", 4096/16) + `", `
	return []byte("[" + strings.Repeat(s, benchRefillSize/4096) + `"end"]` + "\n")
}

func benchRefill(b *testing.B, d []byte, mk func(d []byte) io.Reader) {
	b.SetBytes(int64(len(d)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		src := NewTokenSource(mk(d))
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

func benchBytesReader(d []byte) io.Reader  { return bytes.NewReader(d) }
func benchCappedReader(d []byte) io.Reader { return &boundaryReader{d: d, n: 4096} }

func BenchmarkTokenSource_OneLongString_BytesReader(b *testing.B) {
	benchRefill(b, benchRefillOneString(), benchBytesReader)
}

func BenchmarkTokenSource_OneLongString_Capped4K(b *testing.B) {
	benchRefill(b, benchRefillOneString(), benchCappedReader)
}

func BenchmarkTokenSource_ShortStrings_BytesReader(b *testing.B) {
	benchRefill(b, benchRefillShortStrings(), benchBytesReader)
}

func BenchmarkTokenSource_ShortStrings_Capped4K(b *testing.B) {
	benchRefill(b, benchRefillShortStrings(), benchCappedReader)
}
