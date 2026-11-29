// Package expand is the expression engine of package eval: the $[...] and .[...]
// expansion, the strict path lookup, the script functions and the conversions
// between nodes and the Go values an expression sees.
//
// It is eval's, and eval is where it is documented and exported: every exported
// name here is reached through eval's of the same name. It is a package of its own
// so that mergeop, whose !let expands its bindings with it, can do so without
// importing eval, whose registry links !file's HTTP client and !exec's os/exec into
// every program that patches (y0negsbdh12krhva1dng).
package expand
