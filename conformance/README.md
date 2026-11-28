# Tony conformance corpus

This directory states what a Tony reader accepts and refuses and what Tony's
operations do, in files any implementation can read. go-tony runs it in
`go-tony/conformance_test.go`; a second implementation runs the same files and passes
the same cases.

## Layout

One [txtar](https://pkg.go.dev/golang.org/x/tools/txtar) file per subject. A txtar
file is a sequence of sections, each opened by a line `-- <name> --` and holding every
line up to the next such line, ending in a newline. Text before the first section is
commentary; here it says where each range of cases came from.

Section names are `<case>/<part>`: the case is a three-digit number, and the parts of
one case share it. A part ending in `.tony` is a Tony document, `.json` a JSON one.

Tony documents are read with their comments dropped, except in `comments.txtar`,
where they are kept and where they go is the point. The operations' handling of
comments is not stated yet.

| file | parts | the case holds when |
|---|---|---|
| `parse.txtar` | `in.tony` `ir.json` `encoded.tony` | in reads as a value equal to ir.json; encoded.tony reads as that value too, and so does the implementation's own encoding of it |
| `comments.txtar` | `about` `in.tony` `ir.json` `encoded.tony` | as for `parse.txtar`, with comments kept in reading and in writing; `about` names the go-tony test the case came from |
| `refuse.txtar` | `in.tony` [`error`] | in is refused |
| `patch.txtar` | `doc.tony` `patch.tony` `want.tony` | patching doc with patch gives a value equal to want |
| | `doc.tony` `patch.tony` `error` | patching doc with patch is refused |
| `match.txtar` | `doc.tony` `match.tony` `want` | matching doc against match answers `want`, `true` or `false` |
| `trim.txtar` | `doc.tony` `match.tony` `want.tony` | trimming doc to match gives a value equal to want |
| `diff.txtar` | `a.tony` `b.tony` [`diff.tony`] | patching a with the implementation's diff of a and b gives the same data as b, and so does patching a with diff.tony |

A diff case without `diff.tony` holds when a and b have no diff. An `error` part lists
text go-tony's message contains, one per line; only go-tony is held to it.

## Equality

Two notions are used, and each case says which.

**Equal value** (parse, comments, patch, trim): equal [IR](../docs/ir.md), as its
JSON form gives it -- type, tag, the fields of an object in order, values, and the
comments it holds -- with presentation tags left out. The presentation tags are
`!bracket`, `!literal`, `!hex`, `!oct`, `!bin` and `!exp`: they record how a value
was written and not what it is.

**Same data** (diff): equal values with comments left out and the fields of an
object compared as a set. Diff is order-blind, and Patch imposes the order.

## What only go-tony is held to

go-tony's runner checks more than the cases require, and those checks are not part
of the contract:

- a value reads as `ir.json` with its presentation tags too, and encodes exactly as
  `encoded.tony`, or as a patch case's `want.tony`, is written (go-tony's normalized
  form); writing what that reads back as gives the same text again;
- a refusal's message says what its `error` part says;
- Diff produces `diff.tony` exactly, and reversing it twice with libdiff gives it
  back. Another implementation's diff may differ from `diff.tony`, as long as it
  applies;
- an explained match answers as the plain one, and a failed match says why.

## Numbers

`ir.json` writes an integer as `int` and anything else as `float`. go-tony reads an
integer as int64 and anything else as float64, and refuses what neither holds; the
format bounds neither magnitude nor precision, so that refusal is not in
`refuse.txtar`. An implementation compares `int` exactly: in JavaScript that means
BigInt past 2^53.

## Adding a case

Append a case with the next number to its file, then run `go test -run
TestConformance .` in `go-tony`. Cases are never renumbered: other implementations
and issues may cite them by number.
