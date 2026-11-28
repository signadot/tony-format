# Tony conformance corpus

This directory states what Tony's operations do, in files any implementation can
read. go-tony runs it in `go-tony/conformance_test.go`; a second implementation runs
the same files and passes the same cases.

## Layout

One [txtar](https://pkg.go.dev/golang.org/x/tools/txtar) file per operation. A txtar
file is a sequence of sections, each opened by a line `-- <name> --` and holding every
line up to the next such line, ending in a newline. Text before the first section is
commentary.

Section names are `<case>/<part>`: the case is a three-digit number, and the parts of
one case share it. A part ending in `.tony` is a Tony document.

| file | parts | the case holds when |
|---|---|---|
| `patch.txtar` | `doc.tony` `patch.tony` `want.tony` | patching doc with patch gives a value equal to want |
| | `doc.tony` `patch.tony` `error` | patching doc with patch is refused; `error` is go-tony's message, for reference only |
| `match.txtar` | `doc.tony` `match.tony` `want` | matching doc against match answers `want`, `true` or `false` |
| `trim.txtar` | `doc.tony` `match.tony` `want.tony` | trimming doc to match gives a value equal to want |
| `diff.txtar` | `a.tony` `b.tony` `diff.tony` | patching a with the implementation's diff of a and b gives the same data as b, and so does patching a with `diff.tony` |

A diff case without `diff.tony` holds when a and b have no diff.

## Equality

Two notions are used, and each case says which.

**Equal value** (patch, trim): equal [IR](../docs/ir.md) -- type, tag, the fields of an
object in order, values, and comments -- with presentation tags left out. The
presentation tags are `!bracket`, `!literal`, `!hex`, `!oct`, `!bin` and `!exp`: they
record how a value was written and not what it is.

**Same data** (diff): equal values with comments left out as well, and the fields of
an object compared as a set. A diff need not carry comments, and Diff is order-blind.

## What only go-tony is held to

go-tony's runner checks more than the cases require, and those checks are not part
of the contract:

- a patch result encodes exactly as `want.tony` is written (go-tony's normalized
  encoding);
- Diff produces `diff.tony` exactly, and reversing it twice with libdiff gives it
  back. Another implementation's diff may differ from `diff.tony`, as long as it
  applies;
- an explained match answers as the plain one, and a failed match says why.

## Adding a case

Append a case with the next number to the operation's file, then run
`go test -run TestConformance .` in `go-tony`. Cases are never renumbered: other
implementations and issues may cite them by number.
