# encode: a head comment on an object's first value is written above the key, where it reads back as the object's, so a read and write moves it

The encoder writes a head comment on a field's value above the field's key. For any field but the first that reads back as written. For the first it does not: a comment above an object's first key is the object's (as above an array's first '- ' is the array's, haw04psch12ksnn2j1n0). The first value's own head comment is written after its key, between the key and the value -- the spelling the parser reads it from.

Minimal: the IR `{a: <# c> 1, b: 2}` encodes as

```tony
# c
a: 1
b: 2
```

which reads back as `<# c>{a: 1, b: 2}`. The spelling `a:\n  # c\n  1` reads back as the original, so a form exists; inside brackets the encoder already uses it (conformance/comments.txtar 027 writes `spec: {\n  a:\n    # inside\n    1\n}`).

So a read and a write moves the comment. `a:\n  # c\n  1\nb: 2\n` reads as a comment on a's value and is written `# c\na: 1\nb: 2\n`, which reads back as the document's; `o v -c -w` writes that into the file. The precondition is a comment between a block object's first key and its value.

Diff also makes the shape: a comment-keeping diff of an array in which a commented element is inserted, deleted or replaced puts the element's comment on the first value of the `!arraydiff` object. Applied in memory the diff is right; written and read back it is not:

```
$ cat a.tony
items:
- a
- b
$ cat b.tony
items:
- a
- # c
  c
- b
$ o diff -c a.tony b.tony > d.tony; cat d.tony
items: !arraydiff
  # c
  1: !insert c
$ o patch -c -f d.tony a.tony
items:
# c
- a
- c
- b
```

The comment moved from the inserted element to the array. Found while recording conformance/diff-comments.txtar: cases 015-017 and 019-021 (from TestDiffCommentsArrayElementInsertedOrDeleted) show it; 018, a commented object inserted, diffs to another shape and reads back correctly. For a deletion the stray comment appears on the array where b has none; for a replace, both old and new comments end up on the element.

## Proposed

The encoder would write a head comment on a block object's first value after the key, as `k:\n  # c\n  v`, the form that reads back as written. The conformance corpus would then gain that input in comments.txtar, record diff.tony for those six, and check that a written diff read back applies.
