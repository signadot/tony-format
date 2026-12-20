package patches

import (
	"cmp"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/signadot/tony-format/go-tony/ir"
	"github.com/signadot/tony-format/go-tony/ir/kpath"
	"github.com/signadot/tony-format/go-tony/mergeop"
	"github.com/signadot/tony-format/go-tony/stream"
	"github.com/signadot/tony-format/go-tony/system/logd/api"
	"github.com/signadot/tony-format/go-tony/system/logd/storage/internal/dlog"
)

// StreamingProcessor applies patches to streaming events without materializing
// the full document. Only subtrees that need patching are materialized.
type StreamingProcessor struct{}

// NewStreamingProcessor creates a new streaming patch processor.
func NewStreamingProcessor() *StreamingProcessor {
	return &StreamingProcessor{}
}

// ApplyPatches applies patches to base events, writing results to sink.
// Patches are applied in order for each patched path.
//
// The patches are in commit order, and each is applied where it states something
// ([Roots]); one stated beneath another patch's root is folded into the subtree at that
// root, in commit order, not dropped. A subtree the patches delete is written as nothing,
// its key with it. A patch at a path the base does not reach is grafted at the deepest
// point of the base that exists, as a key where it sorts among its parent's keys, so a
// base whose object keys are sorted gives events whose object keys are sorted. A missing
// path that goes through an index or a sparse index cannot be created here and is an
// error. With no base events, the patches are folded from null.
func (sp *StreamingProcessor) ApplyPatches(baseEvents stream.EventReader, patches []*ir.Node, sink stream.EventWriter) error {
	// Build patch value index: path → ordered patch nodes
	patchValues, err := buildPatchValueIndex(patches)
	if err != nil {
		return fmt.Errorf("failed to build patch index: %w", err)
	}

	// Create collector for detecting patched subtrees
	// We use a minimal index that just tracks which paths have patches
	patchIndex := NewPatchIndex()
	for path := range patchValues {
		// Add a non-nil empty slice so HasPatches returns true
		patchIndex.byPath[path] = make([]*dlog.Entry, 0)
	}
	collector := NewSubtreeCollector(patchIndex)

	// A patch can only be applied where the base stream passes through its root path.
	// A write that CREATES structure has no such path — the base has never heard of it —
	// so without this the patch is dropped, and since createSnapshot runs through here
	// too, the next snapshot is built from the same dropped patch and the subtree is gone
	// from the snapshot chain for good. unreached tracks those and grafts them on at the
	// deepest point of the base that does exist.
	unreached := newUnreachedPatches(patchValues)

	// A key whose value is about to be patched is held rather than written: the patch may
	// resolve the value to nothing, and then the key must not appear either. The collector
	// deliberately leaves the key to us (see SubtreeCollector.ProcessEvent), and by the
	// time the patched value is known the key would already be in the sink.
	var heldKey *stream.Event

	hasBaseEvents := false
	for {
		ev, err := baseEvents.ReadEvent()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		hasBaseEvents = true

		// Process event through collector to detect patched paths
		collected, err := collector.ProcessEvent(ev)
		if err != nil {
			return err
		}

		// The collector holds a comment for the value it describes, so that the
		// value is patched WITH it. Exactly one of the two owns each event: what it
		// hands back was held for a value it did not collect and belongs in the
		// stream here, and what it took must not also be written
		// (3cdjz00jh12krns4g1n0).
		for _, held := range collector.Release() {
			if err := sink.WriteEvent(&held); err != nil {
				return err
			}
		}
		if collector.Took() {
			continue
		}

		// If we collected a complete subtree, apply patches and emit
		if collected != nil {
			patchedNode, err := applyPatchesToNode(collected.Node, patchValues[collected.Path])
			if err != nil {
				return err
			}
			unreached.reached(collected.Path)

			// The patches deleted this subtree. Absent is written by writing nothing —
			// which is what every layer above already reads as null state — so drop the
			// key that would have introduced it. At the document root there is no key,
			// and an array element has none either: dropping it removes the element and
			// shifts the rest, which is what deleting an array element means.
			if patchedNode == nil {
				heldKey = nil
				continue
			}

			if heldKey != nil {
				if err := sink.WriteEvent(heldKey); err != nil {
					return err
				}
				heldKey = nil
			}

			// Emit patched subtree as events
			if err := emitNode(patchedNode, sink); err != nil {
				return err
			}
			continue
		}

		// If collector is actively collecting, skip emitting base events
		if collector.IsCollecting() {
			continue
		}

		// Track the base's shape so a patch whose path the base never reaches can still
		// be grafted on, and emit any graft that belongs at this point in the stream.
		handled, err := unreached.observe(ev, sink)
		if err != nil {
			return err
		}
		if handled {
			continue // the event was replaced by a graft (a scalar becoming a subtree)
		}

		// This key's value is about to be collected and patched: hold it until we know
		// whether there is a value to write.
		if collector.PendingPath() != "" {
			held := *ev
			heldKey = &held
			continue
		}

		// Not actively collecting, pass through
		if err := sink.WriteEvent(ev); err != nil {
			return err
		}
	}

	if heldKey != nil {
		return fmt.Errorf("base document ended after key %q with no value", heldKey.Key)
	}

	if hasBaseEvents && !unreached.empty() {
		return fmt.Errorf("patch paths not reachable in the base document: %v", unreached.paths())
	}

	// Handle empty base with patches: apply all patches in order starting from null.
	// With no base there is nothing to stream them into, so the result is materialized.
	if !hasBaseEvents && len(patches) > 0 {
		result := ir.Null()
		for _, patch := range patches {
			if patch == nil {
				continue
			}
			// A delete leaves nil, and tony.Patch panics if handed one as the document.
			// Absent is null here, so a delete followed by a write rebuilds from null.
			if result == nil {
				result = ir.Null()
			}
			next, err := api.StepState(result, patch)
			if err != nil {
				return err
			}
			result = next
		}
		if result == nil {
			return nil // everything folded away: no events is the null state
		}
		if err := emitNode(result, sink); err != nil {
			return err
		}
	}

	return nil
}

// buildPatchValueIndex builds a map from path to the ordered nodes to apply there.
//
// Patch roots are read from each entry's structure (walkAndCollectPatchRoots), at whatever
// depth the entry states something. Roots that are dominated — an ancestor path also carries a root,
// in this entry or any other in the range — are NOT dropped. The subtree at the
// dominating path is collected and patched as a unit, so a dropped descendant root is a
// write that silently disappears: with a snapshot in the base, an ancestor write erased
// every descendant write made since that snapshot.
//
// Instead, each entry is navigated to the dominating path and contributes whatever it
// holds there, in commit order. docs/streaming_patch_processor.md describes this as
// applying the patches sequentially at the dominating path, which is what the worked
// example in that doc does; only the implementation diverged.
//
// Every path here is parsed exactly once, into `parsed`, and every comparison after
// that is between parsed forms. The paths arrive as strings whose structure the walk
// below already knows, and each one is compared many times — against every other root
// for dominance, and once per entry for containment. Re-parsing at each comparison put
// kpath.parseKFrag at half the CPU of a server replaying a long delta log, with mallocgc
// under it (issue ps8kfs9dh12kr777fnn0).
func buildPatchValueIndex(patches []*ir.Node) (map[string][]*ir.Node, error) {
	rootPaths := make(map[string]bool)
	entryRoots := make([]map[string]*ir.Node, len(patches))
	for i, patch := range patches {
		if patch == nil {
			continue
		}
		roots := map[string]*ir.Node{}
		walkAndCollectPatchRoots(patch, "", func(node *ir.Node, path string) {
			roots[path] = node
			rootPaths[path] = true
		})
		entryRoots[i] = roots
	}
	if len(rootPaths) == 0 {
		return map[string][]*ir.Node{}, nil
	}

	parsed := make(map[string]*kpath.KPath, len(rootPaths))
	for path := range rootPaths {
		if path == "" {
			parsed[path] = nil // the document root, which a nil KPath denotes
			continue
		}
		kp, err := kpath.Parse(path)
		if err != nil {
			return nil, fmt.Errorf("failed to parse path %q: %w", path, err)
		}
		parsed[path] = kp
	}

	applyPaths, dominator := maximalPaths(parsed)
	isApplyPath := make(map[string]bool, len(applyPaths))
	for _, path := range applyPaths {
		isApplyPath[path] = true
	}

	// Commit order is the order of `patches`, so the outer loop must be over entries.
	// Within one entry the order is immaterial: an entry contributes at most one node
	// per apply path, so no apply path sees two of its writes out of order.
	result := make(map[string][]*ir.Node, len(applyPaths))
	folded := make(map[string]bool, len(applyPaths))
	for i, patch := range patches {
		if patch == nil {
			continue
		}
		clear(folded)
		for rootPath, node := range entryRoots[i] {
			// A root exactly at an apply path contributes that node, as it always has.
			// Re-deriving it by navigating from the entry root would be equivalent only
			// for plain field paths — GetKPath does not resolve a sparse-index segment
			// ("items{1}") back to the node the walk found, so navigating unconditionally
			// silently dropped sparse-array patches.
			if isApplyPath[rootPath] {
				result[rootPath] = append(result[rootPath], node)
				continue
			}
			// Otherwise this root was dominated: navigate to the applied path so the
			// write is folded in rather than discarded. Several dominated roots in one
			// entry fold to the same subtree, which is contributed once.
			path, ok := dominator[rootPath]
			if !ok || folded[path] {
				continue
			}
			folded[path] = true
			if sub, ok := subtreeAt(patch, path); ok {
				result[path] = append(result[path], sub)
			}
		}
	}
	return result, nil
}

// maximalPaths returns the paths with no strict ancestor in the set — the paths at
// which subtrees will be collected and patched — sorted for determinism, along with
// the apply path that dominates each of the remaining paths. It takes the paths
// already parsed (a nil KPath being the document root).
//
// A path is dominated by at most one apply path: the ancestors of a path form a
// chain, so two apply paths dominating it would be comparable, and an apply path
// with a strict ancestor in the set is not maximal.
//
// Both answers come out of one pass over the paths in segment order, in which an
// ancestor immediately precedes its descendants (see comparePaths). Whatever lies
// between a maximal path and a later path it dominates is a descendant of it too,
// and so was skipped — which is why the last maximal path seen is the only candidate
// each path has to test against. Comparing every pair instead is quadratic in the
// number of distinct paths a delta-log range touches, which for a long range is the
// whole cost of reading (issue ps8kfs9dh12kr777fnn0).
func maximalPaths(parsed map[string]*kpath.KPath) ([]string, map[string]string) {
	ordered := make([]string, 0, len(parsed))
	for path := range parsed {
		ordered = append(ordered, path)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return comparePaths(parsed[ordered[i]], parsed[ordered[j]]) < 0
	})

	out := make([]string, 0, len(ordered))
	dominator := make(map[string]string)
	var maxPath string
	var maxKP *kpath.KPath
	haveMax := false
	for _, path := range ordered {
		kp := parsed[path]
		if haveMax {
			if anc, eq := maxKP.AncestorOrEqual(kp); anc && !eq {
				dominator[path] = maxPath
				continue
			}
		}
		out = append(out, path)
		maxPath, maxKP, haveMax = path, kp, true
	}
	sort.Strings(out)
	return out, dominator
}

// comparePaths orders paths lexicographically by segment. The order this produces is
// what maximalPaths relies on: a path sorts immediately before its descendants, and
// anything sorting between a path and one of its descendants is a descendant too.
// Ordering the path STRINGS would not do — '-' sorts below the '.' that starts a
// child segment, so "a-b" would land between "a" and "a.b" without being under "a".
func comparePaths(a, b *kpath.KPath) int {
	for a != nil && b != nil {
		if c := compareSegments(a, b); c != 0 {
			return c
		}
		a, b = a.Next, b.Next
	}
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1 // a is a prefix of b, so an ancestor: it comes first
	default:
		return 1
	}
}

// compareSegments totally orders two path segments: by kind first (so only like is
// compared with like), then by the segment's own value.
func compareSegments(a, b *kpath.KPath) int {
	if ra, rb := segmentRank(a), segmentRank(b); ra != rb {
		return cmp.Compare(ra, rb)
	}
	switch {
	case a.Field != nil:
		return strings.Compare(*a.Field, *b.Field)
	case a.Index != nil:
		return cmp.Compare(*a.Index, *b.Index)
	case a.SparseIndex != nil:
		return cmp.Compare(*a.SparseIndex, *b.SparseIndex)
	case a.Key != nil:
		return strings.Compare(*a.Key, *b.Key)
	}
	return 0 // same kind, both wildcards
}

// segmentRank ranks a segment by kind, keeping each kind's wildcard distinct from
// its concrete form. Patch roots come from a walk of the entry and so are concrete;
// the wildcard ranks are here so the order is total whatever it is handed.
func segmentRank(s *kpath.KPath) int {
	switch {
	case s.FieldAll:
		return 0
	case s.Field != nil:
		return 1
	case s.IndexAll:
		return 2
	case s.Index != nil:
		return 3
	case s.SparseIndexAll:
		return 4
	case s.SparseIndex != nil:
		return 5
	case s.KeyAll:
		return 6
	default:
		return 7 // key
	}
}

// subtreeAt returns the entry's node at path, and whether the entry reaches it.
func subtreeAt(patch *ir.Node, path string) (*ir.Node, bool) {
	if path == "" {
		return patch, true
	}
	// The entry's node AS IT STANDS, comment and all: this is the patch that will
	// be applied at the dominating path, not an answer to what the path names.
	sub, err := patch.GetKPathWith(path, ir.WithComments(true))
	if err != nil || sub == nil {
		return nil, false
	}
	return sub, true
}

// Roots walks a stored entry and hands fn each node the entry states something AT, with
// its path -- the places the base is collected and patched. They are
// read from the entry's own structure, which is the same reading the index and lowering
// make of "where does this part of the patch land" (index.PatchChildren, LowerSites):
//
//	an OPERATION is about the node it is written on, and its operand is not descended
//	into;
//	a LEAF is a write to that path; an ARRAY is a value and a write to its path; an
//	EMPTY container states emptiness there;
//	a COMMENTED node is a statement at that node, comment and value together, so the
//	wrapper is the root and what the comment says travels with the value being
//	installed rather than being dropped on the way in (3cdjz00jh12krns4g1n0).
//
// A plain object with fields is only passed through: it says "something below here
// differs", and a merge of it at this path is a merge of its parts at theirs.
//
// Nothing in the entry marks a root, and nothing needs to: the shape is the statement.
// That is what lets the stored bytes be the delivered bytes -- there is nothing on an
// entry that a delivery, a fold, or a collected node would have to take off first.
// It is the reading this package applies an entry by, for a caller that has to weigh
// where one entry states something against what another has stated (storage's scoped
// watch, which asks whether a baseline delta meets a statement of the scope).
func Roots(patch *ir.Node, fn func(node *ir.Node, path string)) {
	walkAndCollectPatchRoots(patch, "", fn)
}

func walkAndCollectPatchRoots(node *ir.Node, path string, fn func(node *ir.Node, path string)) {
	if node == nil {
		return
	}
	if node.Type == ir.CommentType {
		fn(node, path)
		return
	}
	if hasOperation(node.Tag) {
		fn(node, path)
		return
	}
	if node.Type != ir.ObjectType || len(node.Fields) == 0 {
		fn(node, path)
		return
	}
	for i, field := range node.Fields {
		if i >= len(node.Values) {
			break
		}
		walkAndCollectPatchRoots(node.Values[i], buildChildPath(path, field), fn)
	}
}

// hasOperation reports whether a tag chain names a merge operation. Presentation and data
// labels are not operations: they travel with the value and say nothing about how it
// merges.
func hasOperation(tag string) bool {
	for t := tag; t != ""; {
		head, _, rest := ir.TagArgs(t)
		if head == "" {
			return false
		}
		if mergeop.Lookup(strings.TrimPrefix(head, "!")) != nil {
			return true
		}
		if rest == t {
			return false
		}
		t = rest
	}
	return false
}

// buildChildPath constructs the child path for an object field.
//
// The field name is rendered as a path SEGMENT, which means quoting it when the name
// holds what a path would otherwise read as structure.  Concatenated raw, a field
// named "post.dotted" produced `demo.probe.post.dotted` -- a path naming something
// the document does not have -- and everything downstream read it that way: the
// write was grafted under `post` as a field `dotted`, and a read at the path the
// client asked for found nothing.
//
// This walk runs when patches are folded onto a BASE, so a store showed it from its
// first snapshot onwards and never before; and a value already standing at the
// unsplit path masks it, the read answering with that older value
// (r05ms7nch12ksxttgdn0).
func buildChildPath(parentPath string, field *ir.Node) string {
	switch field.Type {
	case ir.StringType:
		seg := kpath.Field(field.String).String()
		if parentPath == "" {
			return seg
		}
		return parentPath + "." + seg
	case ir.NumberType:
		idx := fieldToInt64(field)
		return parentPath + "{" + strconv.FormatInt(idx, 10) + "}"
	default:
		panic("unsupported field key type in patch tree")
	}
}

// fieldToInt64 extracts int64 from a number field.
func fieldToInt64(field *ir.Node) int64 {
	if field.Int64 != nil {
		return *field.Int64
	}
	if field.Float64 != nil {
		return int64(*field.Float64)
	}
	panic("number field has no numeric value")
}

// applyPatchesToNode applies a sequence of patches to a base node. It takes base over
// (api.StepState), as every fold in this file does its own state: the caller keeps the
// answer.
func applyPatchesToNode(base *ir.Node, patches []*ir.Node) (*ir.Node, error) {
	result := base
	for _, patch := range patches {
		// tony.Patch reports a delete by returning nil, and panics if handed one as the
		// document. Absent is null here, matching the empty-base branch, so a delete
		// followed by a write rebuilds from null instead of crashing. Folding dominated
		// patch roots into their dominating path made that sequence reachable: a delete
		// and a later write to the same subtree now arrive in one list.
		if result == nil {
			result = ir.Null()
		}
		next, err := api.StepState(result, patch)
		if err != nil {
			return nil, err
		}
		result = next
	}
	return result, nil
}

// emitNode converts a node to events and writes them to the sink.
func emitNode(node *ir.Node, sink stream.EventWriter) error {
	events, err := stream.NodeToEvents(node)
	if err != nil {
		return err
	}
	for i := range events {
		if err := sink.WriteEvent(&events[i]); err != nil {
			return err
		}
	}
	return nil
}

// unreachedPatches grafts patch roots the base stream never passes through.
//
// The streaming processor applies a patch when the base's current path equals the
// patch's root path. A write that creates structure — a new key, a whole new subtree —
// has no such path in the base, so it is never applied. This tracks those paths and
// emits them at the deepest point of the base that does exist: as a new key in its parent
// container, in place of a scalar that the patch turns into a subtree, or in place of an
// array beneath which the patch names a field (replaceArray).
//
// Grafted keys must land where they SORT, not at the end: storage keeps object keys
// sorted, and createSnapshot runs through this same code, so an unsorted read result
// becomes an unsorted snapshot. See system/logd/storage/docs/KEY_ORDER.md.
//
// Only plain field segments can be grafted. A missing keyed-array element ("items{42}")
// or array index would have to be created inside an array whose elements have already
// streamed past, and doing that correctly needs the key field, which lives in the
// schema, not here. Those return an error rather than silently dropping the write —
// silently dropping is the bug this exists to fix.
//
// WHAT IS PENDING IS FOUND BY THE CONTAINER IT IS UNDER (under), not by a scan of all of it.
// Every key and every scalar of the base asks what is pending beneath it, and the answer is
// nearly always nothing; scanning every pending path to say so made a read cost the base
// times the paths created since its snapshot, which on a state of megabytes a few hundred
// commits past its snapshot was seconds a read, and minutes for the snapshot that would have
// ended it (viff git-issue e6dqywnah12ks02g4nng).
type unreachedPatches struct {
	values  map[string][]*ir.Node
	pending map[string]bool
	// under is, for each path, the paths that were pending strictly beneath it when the
	// fold began. A path stays listed after it is grafted or reached; pending says which
	// still are.
	under      map[string]*pendingUnder
	stack      []unreachedFrame
	nextSeg    string // object key awaiting its value
	nextIsInt  bool   // that key is an int key, pathed as "{n}"
	sawIntKeys bool   // the innermost container uses int keys
	skipping   int    // depth inside an array of the base that a patch replaced (replaceArray)
}

type unreachedFrame struct {
	path     string
	isArray  bool
	idx      int
	lastKey  string // previous key seen in this container
	unsorted bool   // this container's keys did not arrive in order
}

// pendingUnder is the paths pending beneath one container, and how far the container's
// keys have been passed.
type pendingUnder struct {
	paths []string // strictly beneath the container, in order

	// What follows is read from paths the first time the container is asked for a graft.
	built  bool
	segs   []string            // the field names the graftable paths begin with below the container, in order
	groups map[string][]string // the graftable paths, by that name
	bad    []string            // the paths that cannot be grafted: keyed or indexed below the container
	badErr []error             // why, one for each
	next   int                 // segs before this one sorted before a key already passed
}

func newUnreachedPatches(patchValues map[string][]*ir.Node) *unreachedPatches {
	pending := make(map[string]bool, len(patchValues))
	paths := make([]string, 0, len(patchValues))
	for path := range patchValues {
		pending[path] = true
		paths = append(paths, path)
	}
	sort.Strings(paths)
	// A path is listed under every prefix of it that remainderUnder would call a container
	// of it: one that ends where a segment may begin. A prefix that ends inside a quoted
	// name is listed too, and is no container: nothing in the base is at that path, so
	// nobody asks for it.
	under := map[string]*pendingUnder{}
	list := func(container, path string) {
		c := under[container]
		if c == nil {
			c = &pendingUnder{}
			under[container] = c
		}
		c.paths = append(c.paths, path)
	}
	for _, path := range paths {
		if path == "" {
			continue
		}
		list("", path)
		for i := 1; i < len(path); i++ {
			if c := path[i]; c == '.' || c == '{' || c == '[' {
				list(path[:i], path)
			}
		}
	}
	return &unreachedPatches{values: patchValues, pending: pending, under: under}
}

// pendingUnder is the paths still pending strictly beneath container, in order.
func (u *unreachedPatches) pendingUnder(container string) []string {
	c := u.under[container]
	if c == nil {
		return nil
	}
	var out []string
	for _, p := range c.paths {
		if u.pending[p] {
			out = append(out, p)
		}
	}
	return out
}

// build reads the container's paths into the groups a graft is made of.
func (c *pendingUnder) build(container string) {
	c.built = true
	c.groups = map[string][]string{}
	for _, path := range c.paths {
		rest, _ := remainderUnder(container, path)
		segs, err := fieldSegments(rest)
		if err != nil {
			c.bad = append(c.bad, path)
			c.badErr = append(c.badErr, err)
			continue
		}
		seg := segs[0]
		if _, seen := c.groups[seg]; !seen {
			c.segs = append(c.segs, seg)
		}
		c.groups[seg] = append(c.groups[seg], path)
	}
	sort.Strings(c.segs)
}

func (u *unreachedPatches) empty() bool { return len(u.pending) == 0 }

func (u *unreachedPatches) paths() []string {
	out := make([]string, 0, len(u.pending))
	for p := range u.pending {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func (u *unreachedPatches) reached(path string) { delete(u.pending, path) }

// observe follows the base stream's shape and emits grafts. It reports whether it
// consumed the event; if not, the caller passes the event through as usual.
func (u *unreachedPatches) observe(ev *stream.Event, sink stream.EventWriter) (bool, error) {
	if u.skipping > 0 {
		// Inside an array the patches replaced: its events are not the document's any
		// more, and the replacement has already been written.
		switch ev.Type {
		case stream.EventBeginObject, stream.EventBeginArray:
			u.skipping++
		case stream.EventEndObject, stream.EventEndArray:
			u.skipping--
			if u.skipping == 0 {
				u.advanceIndex()
			}
		}
		return true, nil
	}
	switch ev.Type {
	case stream.EventKey:
		u.nextSeg = ev.Key
		u.nextIsInt = false
		if len(u.pending) > 0 && len(u.stack) > 0 {
			top := &u.stack[len(u.stack)-1]
			if top.lastKey > ev.Key {
				// Keys out of order: this base predates the storage invariant, so
				// position cannot be inferred. Fall back to grafting at the close.
				top.unsorted = true
			}
			top.lastKey = ev.Key
			if !top.unsorted {
				// Storage keeps objects sorted, so a grafted key belongs where it sorts,
				// not at the end. Keys arrive in order, so anything sorting before this
				// one can be emitted now and nothing later can collide with it.
				if err := u.graftUpTo(*top, ev.Key, sink); err != nil {
					return false, err
				}
			}
		}
		return false, nil
	case stream.EventIntKey:
		// A sparse array's keys are int-keyed object fields, pathed as "{n}" — the same
		// form buildChildPath produces. Treating them as values (they are not) made a
		// pending patch look like it lived under the key event, which replaced the key
		// with a materialized node and corrupted the stream.
		u.nextSeg = "{" + strconv.FormatInt(ev.IntKey, 10) + "}"
		u.nextIsInt = true
		return false, nil
	case stream.EventHeadComment, stream.EventLineComment:
		return false, nil // comments carry no path
	case stream.EventBeginObject, stream.EventBeginArray:
		path := u.childPath()
		if ev.Type == stream.EventBeginArray && len(u.pending) > 0 {
			replaced, err := u.replaceArray(path, ev, sink)
			if err != nil {
				return false, err
			}
			if replaced {
				u.skipping = 1
				u.nextSeg = ""
				return true, nil
			}
		}
		u.stack = append(u.stack, unreachedFrame{path: path, isArray: ev.Type == stream.EventBeginArray})
		u.nextSeg = ""
		return false, nil
	case stream.EventEndObject, stream.EventEndArray:
		if len(u.stack) == 0 {
			return false, nil
		}
		top := u.stack[len(u.stack)-1]
		u.stack = u.stack[:len(u.stack)-1]
		u.advanceIndex()
		if len(u.pending) == 0 {
			return false, nil
		}
		// Anything still pending under this container is missing from the base: this is
		// the last chance to add it, just before the container closes.
		return false, u.graftUpTo(top, "", sink)
	default:
		// A scalar. If a patch lives underneath it, the patch turns this value into a
		// subtree, so the base's scalar must be replaced rather than followed by a
		// duplicate key.
		path := u.childPath()
		u.advanceIndex()
		if len(u.pending) == 0 {
			return false, nil
		}
		return u.replaceScalar(path, ev, sink)
	}
}

// childPath is the path of the value about to be read.
func (u *unreachedPatches) childPath() string {
	if len(u.stack) == 0 {
		return "" // document root
	}
	top := u.stack[len(u.stack)-1]
	if top.isArray {
		return top.path + "[" + strconv.Itoa(top.idx) + "]"
	}
	if u.nextIsInt {
		return top.path + u.nextSeg // "{n}" attaches without a dot
	}
	return kpath.ChildField(top.path, u.nextSeg)
}

func (u *unreachedPatches) advanceIndex() {
	if len(u.stack) == 0 {
		return
	}
	top := &u.stack[len(u.stack)-1]
	if top.isArray {
		top.idx++
	}
}

// graftUpTo emits the pending paths whose deepest existing ancestor is this container
// and whose key sorts before `before`. An empty `before` means "everything left", which
// is what the container's closing event asks for.
func (u *unreachedPatches) graftUpTo(f unreachedFrame, before string, sink stream.EventWriter) error {
	c := u.under[f.path]
	if c == nil {
		return nil // nothing was ever pending beneath this container
	}
	if !c.built {
		c.build(f.path)
	}
	// Group by first missing segment: two pending paths under the same missing key must
	// become one key with a merged value, not the same key twice.
	groups := map[string][]string{}
	var order []string
	take := func(seg string) {
		for _, path := range c.groups[seg] {
			if !u.pending[path] {
				continue
			}
			if _, seen := groups[seg]; !seen {
				order = append(order, seg)
			}
			groups[seg] = append(groups[seg], path)
		}
	}
	if before != "" {
		// Mid-container. The keys arrive in order, or this is not called (observe), so
		// what sorted before an earlier key was grafted then, and what is looked at now
		// is what sorts between that key and this one. seg == before is the base's own
		// key: the graft belongs deeper, under it. A path that cannot be grafted may still
		// be reached by an element the base has not streamed yet: only the container's
		// close proves it absent, and that is where the error belongs.
		for ; c.next < len(c.segs) && c.segs[c.next] < before; c.next++ {
			take(c.segs[c.next])
		}
	} else {
		for i, path := range c.bad {
			if u.pending[path] {
				return fmt.Errorf("cannot graft %q into %q: %w", path, f.path, c.badErr[i])
			}
		}
		// Everything left, wherever the keys had got to: a container whose keys did not
		// arrive in order was not grafted into as they passed.
		for _, seg := range c.segs {
			take(seg)
		}
	}
	if len(groups) == 0 {
		return nil
	}
	if f.isArray {
		return fmt.Errorf("cannot graft %v into the array at %q: creating array elements needs the key field", order, f.path)
	}

	for _, seg := range order {
		node := ir.Null()
		for _, path := range groups[seg] {
			rest, _ := remainderUnder(f.path, path)
			nested, err := nestPatches(rest, u.values[path])
			if err != nil {
				return err
			}
			delete(u.pending, path)
			for _, np := range nested {
				if node == nil {
					node = ir.Null()
				}
				node, err = api.StepState(node, np)
				if err != nil {
					return err
				}
			}
		}
		if node == nil || node.Type == ir.NullType {
			continue // every path under this key folded away
		}
		// nestPatches wrapped each patch from the container's perspective, so the fold
		// already carries the key: emit the field name, then the value under it.
		// The fold can leave this key with nothing under it — a write and a later delete
		// of the same path net out, and the key is simply absent from the folded node,
		// exactly as it would be if the entries had been applied to the document
		// directly. Nothing to graft, so nothing to emit.
		// WithComments, because this is not asking what the path NAMES -- it is
		// taking the node to put it back into the stream. The default answer is the
		// value a path names, which is right for a reader and wrong here: the graft
		// re-emitted the value without what had been said above it, so a write to a
		// path the base does not contain arrived comment-less while the stepped
		// head kept it (3cdjz00jh12krns4g1n0).
		// seg is a field NAME, and this asks for a PATH: rendered as a segment, so
		// that a name holding a dot is read as the one field it is.  Handed over
		// raw, `post.dotted` was read as two segments, the lookup found nothing,
		// and the write was dropped here without a word (r05ms7nch12ksxttgdn0).
		value, err := node.GetKPathWith(kpath.Field(seg).String(), ir.WithComments(true))
		if err != nil {
			return fmt.Errorf("graft %q into %q: %w", seg, f.path, err)
		}
		if value == nil {
			continue
		}
		if err := sink.WriteEvent(&stream.Event{Type: stream.EventKey, Key: seg}); err != nil {
			return err
		}
		if err := emitNode(value, sink); err != nil {
			return err
		}
	}
	return nil
}

// replaceArray handles an array in the base that a patch underneath addresses by FIELD:
// an object-shaped write descending into a path that holds an unkeyed array. It answers
// what tony.Patch answers for the same pair -- an object patch over an array replaces it,
// as it replaces a scalar (patch.go, absentAt) -- and it answers at the array's OPEN,
// which is the only place it can: graftUpTo runs at a container's close, after the array's
// elements have already streamed to the sink, and its refusal there left a store that had
// accepted the write unable to read the path it landed under, or the root, until something
// replaced the path whole (0v2ws9w4h12kr7stm5n0). Only a snapshot base reaches it: an
// array that is itself a patch in the fold has a root at its path, and a field beneath it
// is dominated by that root and applied through tony.Patch at the path.
//
// Only the pending paths that name a plain FIELD beneath the array take part; a pending
// element or sparse-index path stays pending and is answered as it always was, since no
// object can hold it. The replacement is folded from null, the array discarded, which is
// the object-over-array answer: a delete beneath it leaves an empty object, not nothing.
// The object starts out wearing the array's own tag, because that is what tony.Patch's
// merged container wears -- presentation is the document's -- and a store with the array
// in a snapshot has to read byte for byte as one without. Returns true when the array's
// open has been replaced; the caller then drops the array's events through its close.
func (u *unreachedPatches) replaceArray(path string, open *stream.Event, sink stream.EventWriter) (bool, error) {
	var under []string
	for _, p := range u.pendingUnder(path) {
		rest, _ := remainderUnder(path, p)
		if _, err := fieldSegments(rest); err != nil {
			continue // an element or sparse index: not something an object holds
		}
		under = append(under, p)
	}
	if len(under) == 0 {
		return false, nil
	}
	node := ir.FromKeyVals(nil)
	node.Tag = open.Tag
	for _, p := range under {
		rest, _ := remainderUnder(path, p)
		nested, err := nestPatches(rest, u.values[p])
		if err != nil {
			return false, err
		}
		delete(u.pending, p)
		for _, np := range nested {
			if node == nil {
				node = ir.Null()
			}
			node, err = api.StepState(node, np)
			if err != nil {
				return false, err
			}
		}
	}
	if node == nil {
		node = ir.Null()
	}
	return true, emitNode(node, sink)
}

// replaceScalar handles a scalar in the base that a patch underneath turns into a
// subtree. Returns true when the scalar event has been replaced.
func (u *unreachedPatches) replaceScalar(path string, ev *stream.Event, sink stream.EventWriter) (bool, error) {
	under := u.pendingUnder(path)
	if len(under) == 0 {
		return false, nil
	}

	base, err := stream.EventsToNode([]stream.Event{*ev})
	if err != nil {
		return false, fmt.Errorf("materializing the scalar at %q: %w", path, err)
	}
	replaced := false
	for _, p := range under {
		rest, _ := remainderUnder(path, p)
		nested, err := nestPatches(rest, u.values[p])
		if err != nil {
			return false, err
		}
		delete(u.pending, p)
		for _, np := range nested {
			if base == nil {
				base = ir.Null()
			}
			base, err = api.StepState(base, np)
			if err != nil {
				return false, err
			}
			replaced = true
		}
	}
	if !replaced {
		return false, nil
	}
	if base == nil {
		base = ir.Null()
	}
	return true, emitNode(base, sink)
}

// remainderUnder returns path's remainder below container, and whether path is strictly
// under it. Segment boundaries are respected, so "ab" is not under "a".
func remainderUnder(container, path string) (string, bool) {
	if container == "" {
		if path == "" {
			return "", false
		}
		return path, true
	}
	if len(path) <= len(container) || path[:len(container)] != container {
		return "", false
	}
	switch path[len(container)] {
	case '.':
		return path[len(container)+1:], true
	case '{', '[':
		// A keyed or indexed segment: under the container, but not graftable. Returning
		// it lets graftUpTo produce a real error instead of dropping the write.
		return path[len(container):], true
	default:
		return "", false
	}
}

// fieldSegments is a remainder as its plain field names, from a single parse.
//
// A field name holding a dot is QUOTED, and the quotes are what say the dot belongs
// to the name.  Scanning bytes for '.' walked straight through them, so a write at
// `demo.probe."post.dotted"` was grafted under a field `post` holding a field
// `dotted`: the read at the path the client named then found nothing, the write
// having reported a commit.  Only a write folded onto a snapshot base comes through
// here, which is why a store showed this the moment it crossed its first snapshot
// and never before -- and why a prior write at the same address masks it, the read
// answering with the older value still standing at the unsplit path
// (r05ms7nch12ksxttgdn0).
//
// kpath's own splitter is used instead, which knows what a segment is. It panics on
// a path it cannot read, and a remainder arriving here may be keyed or indexed by
// design -- remainderUnder hands those over so that the error below names them --
// so the path is read before it is split.
func fieldSegments(rest string) ([]string, error) {
	if rest == "" {
		return nil, fmt.Errorf("empty path remainder")
	}
	if rest[0] == '{' || rest[0] == '[' {
		return nil, fmt.Errorf("segment %q is not a plain field", rest)
	}
	kp, err := kpath.Parse(rest)
	if err != nil {
		return nil, fmt.Errorf("segment %q is not a plain field: %w", rest, err)
	}
	// ONE parse answers everything, because a parsed segment already HOLDS its field
	// name, unquoted. Splitting the remainder to strings and asking each of them what
	// its field name is re-parsed the same bytes once per segment -- and re-quoted every
	// segment on the way out of SplitAll, only for SegmentFieldName to unquote it again.
	// Walked down a path a segment at a time, that was quadratic in the path's length and
	// it ran per record, per read; a key that has to be quoted (`"signadot/x#42"` -- for
	// the / and the #, neither of them an escape) paid a decode on every one of those
	// parses.
	//
	// Every segment has to be a plain field: a keyed or indexed one anywhere in the
	// remainder cannot be created here, and saying so before any of them is returned
	// keeps the caller from grafting half of it.
	var segs []string
	for n := kp; n != nil; n = n.Next {
		if n.Field == nil {
			return nil, fmt.Errorf("segment %q is keyed or indexed, which cannot be created here", rest)
		}
		segs = append(segs, *n.Field)
	}
	return segs, nil
}

// nestPatches wraps each patch under rest -- structurally, and nothing more.
//
// EACH patch is wrapped in the objects named by rest, and the caller applies them in
// order -- they are not folded first and the result wrapped. The difference shows when a
// write is later deleted: folding first collapses "{b: {c: 1}} then {b: {c: !delete}}" to
// nothing, while the log's own semantics leave "{b: {}}" behind, because the delete
// removes c and not the b that the earlier write created. Wrapping each node keeps every
// step identical to applying the entries to the document directly.
//
// It used to APPLY them, to null and to each other, and answer with the single node
// that came out. That is not composition: applying a patch consumes the operations
// in it, and !raw is the one whose whole purpose is to be consumed -- it installs
// its subtree AS DATA, tags intact. So an escaped document came back out of the
// fold with its operators bare, the caller applied that result as a patch, and the
// operators which had been escaped were live again: every read of the store then
// answered `irtype patching "null" gave cannot patch with irtype operation`, and no
// later write could repair it.
//
// A patch is applied once, by whoever is accumulating the state. What is nested
// here is still a patch.
func nestPatches(rest string, values []*ir.Node) ([]*ir.Node, error) {
	segs, err := fieldSegments(rest)
	if err != nil {
		return nil, err
	}

	res := make([]*ir.Node, 0, len(values))
	for _, pn := range values {
		wrapped := pn
		for i := len(segs) - 1; i >= 0; i-- {
			wrapped = ir.FromKeyVals([]ir.KeyVal{{Key: ir.FromString(segs[i]), Val: wrapped}})
		}
		res = append(res, wrapped)
	}
	return res, nil
}
