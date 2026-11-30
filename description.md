# encode: a tagged block value's line comment is written before its tag

With comments on, a field whose value is a tagged block container with a line comment encodes the comment before the tag:

    a: !and   # c        encodes as        a:   # c !and
    - 1                                     - 1
    - 2                                     - 2

The tag becomes comment text, so a reader of the output gets an untagged list. Parsing is right (the tag is on the Array, the comment on its .Comment); writeBlockLatch in encode/encode.go runs before encodeObjectValue writes the tag.

Seen in viff (signadot/viff#24): charters are re-encoded with comments, so `value: !and   # c` installed as a plain list and the rule never fired. Array elements and the document root are not affected: there the parser reads the comment as a head comment, which the encoder writes before the tag on purpose.