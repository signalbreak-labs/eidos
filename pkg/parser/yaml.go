package parser

import (
	"strings"
)

// Alias-expansion guardrails. An alias becomes a deep copy of the node it
// names, and that node can itself contain already-expanded aliases, so a small
// crafted document can otherwise grow exponentially while it is being parsed.
// Both caps apply to the whole document and are checked as each copied node is
// created.
const (
	// maxAliasExpansions caps the number of alias resolutions per document.
	maxAliasExpansions = 10000
	// maxAliasExpansionBytes caps the cumulative estimated size of the copies.
	// It uses the same per-node estimate as the memory budget, so the two
	// guardrails are comparable.
	maxAliasExpansionBytes = 64 << 20 // 64 MiB
)

// yamlParser is a recursive-descent parser for YAML 1.2. Methods that parse a
// block node leave the cursor on the next content character, past the
// whitespace, comments and line breaks that follow the node; methods that
// parse anything smaller leave it directly behind what they parsed.
type yamlParser struct {
	cursor
	// anchors maps a name to its most recent anchor. The entry exists from the
	// moment the anchor is read, so an alias inside the anchored node itself
	// is recognized instead of resolving to an older anchor.
	anchors map[string]*yamlAnchor
	// tagHandles holds the %TAG directives.
	tagHandles map[string]string
	aliasCount int
	aliasBytes int64
}

// yamlAnchor is an anchored node. node is nil until the node is complete.
type yamlAnchor struct {
	node Node
}

// yamlProps are the properties that may precede a node.
type yamlProps struct {
	anchor *yamlAnchor
	tag    string // resolved tag, "" if there is none
	loc    SourceLocation
}

func (p yamlProps) empty() bool { return p.anchor == nil && p.tag == "" }

// blockContext describes where a block node appears.
type blockContext struct {
	// parent is the indentation of the enclosing collection, or -1 at the
	// document root. A node on a later line must be indented further.
	parent int
	// seqAtParent allows a sequence at the parent's own indentation, which is
	// the usual style for a sequence that is a mapping value.
	seqAtParent bool
	// compact allows a block collection to start on the current line, as in
	// "- key: value".
	compact bool
	// owner locates the key or "-" that introduces the node. It is the location
	// of a value that is left out, and of a collection that starts on a later
	// line: that is where a reader looks for it. It is the zero value at the
	// document root.
	owner SourceLocation
}

func loadYAML(file string, data []byte, opts ...Option) (Node, error) {
	c, err := newCursor(file, data, opts)
	if err != nil {
		return nil, err
	}
	if err := c.checkPrintable(); err != nil {
		return nil, err
	}
	p := &yamlParser{cursor: c, anchors: map[string]*yamlAnchor{}}
	if err := p.parseDirectives(); err != nil {
		return nil, err
	}
	p.skipDocumentMarkers()
	if p.eof() {
		return nil, errorAt(SourceLocation{File: file, Line: 1, Column: 1}, "empty YAML document")
	}
	node, err := p.parseBlockNode(blockContext{parent: -1})
	if err != nil {
		return nil, err
	}
	// Only one document is parsed, and a second one must not be silently
	// ignored or merged. A trailing marker without content is harmless.
	p.skipDocumentMarkers()
	if !p.eof() {
		return nil, p.errorf("unexpected extra content after document")
	}
	return node, nil
}

// checkPrintable rejects control characters, which YAML does not allow even in
// comments. Double-quoted scalars can contain them in escaped form.
func (c *cursor) checkPrintable() error {
	for i := 0; i < len(c.src); i++ {
		if b := c.src[i]; b < ' ' && !isBlank(b) && !isBreak(b) {
			c.moveTo(i)
			return c.errorf("control character %U is not allowed in YAML; escape it in a double-quoted string", b)
		}
	}
	return nil
}

// parseDirectives parses the %YAML and %TAG lines that may precede a document.
func (p *yamlParser) parseDirectives() error {
	p.skipSeparation()
	seen := map[string]bool{}
	for p.col == 0 && p.cur() == '%' {
		loc := p.loc()
		start := p.pos
		p.skipToBreak()
		line := p.src[start:p.pos]
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		id := fields[0]
		switch id {
		case "%YAML":
			if len(fields) != 2 || !strings.HasPrefix(fields[1], "1.") {
				return errorAt(loc, "unsupported YAML version directive; only YAML 1.x documents can be read")
			}
		case "%TAG":
			if len(fields) != 3 || !strings.HasPrefix(fields[1], "!") || !strings.HasSuffix(fields[1], "!") {
				return errorAt(loc, "invalid %%TAG directive; expected \"%%TAG !handle! prefix\"")
			}
			id = "%TAG " + fields[1]
			if p.tagHandles == nil {
				p.tagHandles = map[string]string{}
			}
			p.tagHandles[fields[1]] = fields[2]
		}
		if seen[id] {
			return errorAt(loc, "duplicate %s directive", id)
		}
		if err := p.account(scalarNodeCost(line)); err != nil {
			return err
		}
		seen[id] = true
		p.skipSeparation()
	}
	if len(seen) > 0 && !strings.HasPrefix(p.src[p.pos:], "---") {
		return p.errorf("expected a document start marker (---) after the directives")
	}
	return nil
}

// skipDocumentMarkers skips any document start (---) and end (...) markers
// together with the whitespace and comments around them.
func (p *yamlParser) skipDocumentMarkers() {
	p.skipSeparation()
	for p.atDocumentMarker() {
		p.advanceTo(p.pos + 3)
		p.skipSeparation()
	}
}

// atDocumentMarker reports whether the cursor is at a document start or end
// marker. Markers only count in the first column.
func (p *yamlParser) atDocumentMarker() bool {
	if p.col != 0 {
		return false
	}
	rest := p.src[p.pos:]
	return (strings.HasPrefix(rest, "---") || strings.HasPrefix(rest, "...")) && p.separatorAt(3)
}

// atDocumentEnd reports whether no more of the current document follows.
func (p *yamlParser) atDocumentEnd() bool { return p.eof() || p.atDocumentMarker() }

// separatorAt reports whether whitespace, a line break or the end of the input
// follows offset bytes ahead. That is what makes "-", "?" and ":" indicators.
func (p *yamlParser) separatorAt(offset int) bool {
	if p.pos+offset >= len(p.src) {
		return true
	}
	c := p.at(offset)
	return isBlank(c) || isBreak(c)
}

// atIndicator reports whether the cursor is at the block indicator c.
func (p *yamlParser) atIndicator(c byte) bool { return p.cur() == c && !p.eof() && p.separatorAt(1) }

// skipBlanks skips whitespace on the current line.
func (p *yamlParser) skipBlanks() {
	for isBlank(p.cur()) {
		p.advance()
	}
}

// skipToBreak moves to the end of the current line.
func (p *yamlParser) skipToBreak() {
	for !p.eof() && !isBreak(p.cur()) {
		p.advance()
	}
}

// skipSeparation skips whitespace, comments and line breaks.
func (p *yamlParser) skipSeparation() {
	for !p.eof() {
		switch c := p.cur(); {
		case isBlank(c):
			p.advance()
		case isBreak(c):
			p.skipBreak()
		case p.atComment():
			p.skipToBreak()
		default:
			return
		}
	}
}

// atComment reports whether the cursor is at a "#" that starts a comment.
// Elsewhere, as in "C#" or a URL fragment, it is ordinary text.
func (p *yamlParser) atComment() bool {
	if p.cur() != '#' {
		return false
	}
	if p.pos == 0 {
		return true
	}
	prev := p.src[p.pos-1]
	return isBlank(prev) || isBreak(prev)
}

// atLineEnd reports whether only a comment can follow on the current line.
func (p *yamlParser) atLineEnd() bool { return p.eof() || isBreak(p.cur()) || p.atComment() }

// precedingBlanks looks back over the whitespace in front of the cursor. It
// reports whether the cursor is at the first content of its line, and whether
// that whitespace contains a tab.
func (p *yamlParser) precedingBlanks() (startsLine, tab bool) {
	for i := p.pos - 1; i >= 0; i-- {
		switch c := p.src[i]; {
		case c == '\t':
			tab = true
		case c != ' ':
			return isBreak(c), tab
		}
	}
	return true, tab
}

// blockNodeMissing reports whether the content at the cursor does not belong
// to the node described by ctx, which means that the node was left out.
func (p *yamlParser) blockNodeMissing(ctx blockContext) bool {
	if p.atDocumentEnd() {
		return true
	}
	if p.col > ctx.parent {
		return false
	}
	if startsLine, _ := p.precedingBlanks(); !startsLine {
		return false
	}
	return !ctx.seqAtParent || p.col != ctx.parent || !p.atIndicator('-')
}

// parseBlockNode parses the node described by ctx.
func (p *yamlParser) parseBlockNode(ctx blockContext) (Node, error) {
	// Properties on a line of their own describe the whole node, while those
	// directly in front of a mapping key describe only that key.
	var outer yamlProps
	for {
		p.skipSeparation()
		if p.blockNodeMissing(ctx) {
			loc := ctx.owner
			if !outer.empty() {
				loc = outer.loc
			}
			return p.finishScalar(yamlText{plain: true, loc: loc}, outer)
		}
		startCol, startLoc := p.col, p.loc()
		startsLine, tab := p.precedingBlanks()
		inner, err := p.parseProps(false)
		if err != nil {
			return nil, err
		}
		if inner.empty() || !p.atLineEnd() {
			return p.parseBlockContent(ctx, blockStart{
				col:             startCol,
				loc:             startLoc,
				allowCollection: startsLine || ctx.compact,
				startsLine:      startsLine,
				tab:             tab,
			}, outer, inner)
		}
		if outer, err = mergeProps(outer, inner); err != nil {
			return nil, err
		}
	}
}

// blockStart describes the position a block node starts at, including the
// properties on its own line.
type blockStart struct {
	col             int
	loc             SourceLocation
	allowCollection bool // a block collection may start here
	startsLine      bool
	tab             bool // a tab precedes the node
}

// parseBlockContent parses a node after its properties: outer belongs to the
// whole node, and inner to the node or, if a key follows, to the first key of
// a mapping.
func (p *yamlParser) parseBlockContent(ctx blockContext, start blockStart, outer, inner yamlProps) (Node, error) {
	collectionLoc := start.loc
	if start.startsLine && ctx.owner.Line != 0 {
		collectionLoc = ctx.owner
	}
	switch {
	case p.atIndicator('-'), p.atIndicator('?'):
		if !start.allowCollection || !inner.empty() {
			return nil, p.errorf("%q is not allowed here; start the nested block on its own line, or quote the value", p.cur())
		}
		if start.tab {
			return nil, tabError(start.loc)
		}
		if p.cur() == '-' {
			return p.parseBlockSequence(collectionLoc, outer)
		}
		return p.parseBlockMapping(start.col, collectionLoc, nil, outer)
	case p.atIndicator(':'):
		return nil, p.errorf("missing mapping key before ':'")
	case p.cur() == '|', p.cur() == '>':
		props, err := mergeProps(outer, inner)
		if err != nil {
			return nil, err
		}
		text, err := p.scanBlockScalar(ctx.parent)
		if err != nil {
			return nil, err
		}
		node, err := p.finishScalar(text, props)
		if err != nil {
			return nil, err
		}
		p.skipSeparation()
		return node, nil
	}

	line := p.line
	atom, err := p.parseAtom(inner, false)
	if err != nil {
		return nil, err
	}
	p.skipBlanks()
	if p.atIndicator(':') {
		if !start.allowCollection {
			return nil, p.errorf("mapping values are not allowed here; quote the text if the ':' is part of it")
		}
		if start.tab {
			return nil, tabError(start.loc)
		}
		if p.line != line {
			return nil, p.errorf("a mapping key must be on a single line")
		}
		return p.parseBlockMapping(start.col, collectionLoc, atom, outer)
	}
	if atom.plain() {
		if err := p.foldPlain(&atom.text, false, ctx.parent+1); err != nil {
			return nil, err
		}
	}
	node, err := p.finishAtom(atom, outer)
	if err != nil {
		return nil, err
	}
	p.skipSeparation()
	if startsLine, _ := p.precedingBlanks(); !startsLine && !p.eof() {
		return nil, p.errorf("unexpected content %q after the value", abbreviate(p.restOfLine()))
	}
	return node, nil
}

func tabError(loc SourceLocation) error {
	return errorAt(loc, "tab characters cannot be used for indentation in YAML; use spaces")
}

// restOfLine returns the rest of the current line for use in an error message.
func (p *yamlParser) restOfLine() string {
	rest := p.src[p.pos:]
	if i := strings.IndexAny(rest, "\r\n"); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// parseBlockSequence parses the sequence whose first "-" is at the cursor.
func (p *yamlParser) parseBlockSequence(loc SourceLocation, props yamlProps) (Node, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	node := &SequenceNode{SourceLocation: loc}
	if err := p.startCollection(props, "seq"); err != nil {
		return nil, err
	}
	indent := p.col
	for {
		itemLoc := p.loc()
		p.advance()
		item, err := p.parseBlockNode(blockContext{parent: indent, compact: true, owner: itemLoc})
		if err != nil {
			return nil, err
		}
		if err := p.appendItem(node, item); err != nil {
			return nil, err
		}
		if p.atDocumentEnd() || p.col < indent {
			break
		}
		if p.col > indent {
			return nil, p.errorf("wrong indentation in sequence")
		}
		// Anything else at this column belongs to the mapping this sequence is
		// a value of, or is an error there.
		if !p.atIndicator('-') {
			break
		}
		if _, tab := p.precedingBlanks(); tab {
			return nil, tabError(p.loc())
		}
	}
	props.define(node)
	return node, nil
}

// parseBlockMapping parses a mapping whose keys start at column indent. first
// is its first key if that has already been read, in which case the cursor is
// on the ":" behind it.
func (p *yamlParser) parseBlockMapping(indent int, loc SourceLocation, first *yamlAtom, props yamlProps) (Node, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	node := &MapNode{SourceLocation: loc}
	if err := p.startCollection(props, "map"); err != nil {
		return nil, err
	}
	var merges yamlMerges
	for {
		var key yamlKey
		var value Node
		var err error
		if first == nil && p.atIndicator('?') {
			key, value, err = p.parseExplicitEntry(indent)
		} else {
			key, value, err = p.parseImplicitEntry(indent, first)
		}
		if err != nil {
			return nil, err
		}
		first = nil
		if err := p.addEntry(node, &merges, key, value); err != nil {
			return nil, err
		}
		if p.atDocumentEnd() || p.col < indent {
			break
		}
		if p.col > indent {
			return nil, p.errorf("wrong indentation in mapping")
		}
		if _, tab := p.precedingBlanks(); tab {
			return nil, tabError(p.loc())
		}
	}
	if err := p.applyMerges(node, merges); err != nil {
		return nil, err
	}
	props.define(node)
	return node, nil
}

// parseImplicitEntry parses a "key: value" entry. key is the entry's key if it
// has already been read.
func (p *yamlParser) parseImplicitEntry(indent int, atom *yamlAtom) (yamlKey, Node, error) {
	if atom == nil {
		loc := p.loc()
		if p.atIndicator('-') {
			return yamlKey{}, nil, p.errorf("invalid mapping entry: expected \"key: value\", found a sequence item")
		}
		if p.atIndicator(':') {
			return yamlKey{}, nil, p.errorf("missing mapping key before ':'")
		}
		props, err := p.parseProps(false)
		if err != nil {
			return yamlKey{}, nil, err
		}
		text := p.restOfLine()
		if atom, err = p.parseAtom(props, false); err != nil {
			return yamlKey{}, nil, err
		}
		p.skipBlanks()
		if !p.atIndicator(':') {
			return yamlKey{}, nil, errorAt(loc, "invalid mapping entry %q: expected \"key: value\" with a space after the colon", abbreviate(text))
		}
		if p.line != loc.Line {
			return yamlKey{}, nil, p.errorf("a mapping key must be on a single line")
		}
	}
	key, err := p.keyFromAtom(atom)
	if err != nil {
		return yamlKey{}, nil, err
	}
	p.advance() // ':'
	value, err := p.parseBlockNode(blockContext{parent: indent, seqAtParent: true, owner: key.node.SourceLocation})
	return key, value, err
}

// parseExplicitEntry parses a "? key" entry and the ": value" that may follow
// it at the same indentation. Emitters use this form for long keys.
func (p *yamlParser) parseExplicitEntry(indent int) (yamlKey, Node, error) {
	keyLoc := p.loc()
	p.advance() // '?'
	node, err := p.parseBlockNode(blockContext{parent: indent, compact: true, owner: keyLoc})
	if err != nil {
		return yamlKey{}, nil, err
	}
	key, err := p.keyFromNode(node, false)
	if err != nil {
		return yamlKey{}, nil, err
	}
	if p.atDocumentEnd() || p.col != indent || !p.atIndicator(':') {
		value, err := p.newScalar(nil, "", key.node.SourceLocation)
		return key, value, err
	}
	ctx := blockContext{parent: indent, seqAtParent: true, compact: true, owner: p.loc()}
	p.advance() // ':'
	value, err := p.parseBlockNode(ctx)
	return key, value, err
}

// yamlAtom is a scalar, alias or flow collection that may turn out to be
// either a value or a mapping key. Exactly one of node and text is set.
type yamlAtom struct {
	node  Node
	alias bool
	text  yamlText
	props yamlProps
}

// plain reports whether the atom is a plain scalar, which can continue on
// later lines if it is not a key.
func (a *yamlAtom) plain() bool { return a.node == nil && a.text.plain }

// parseAtom parses the atom at the cursor, which has the given properties. A
// plain scalar is read only up to the end of its first line.
func (p *yamlParser) parseAtom(props yamlProps, flow bool) (*yamlAtom, error) {
	atom := &yamlAtom{props: props}
	var err error
	switch p.cur() {
	case '*':
		if !props.empty() {
			return nil, p.errorf("an alias cannot have an anchor or a tag")
		}
		atom.alias = true
		atom.node, err = p.parseAlias()
	case '[':
		atom.node, err = p.parseFlowSequence(props)
	case '{':
		atom.node, err = p.parseFlowMapping(props)
	case '"', '\'':
		atom.text, err = p.scanQuoted()
	default:
		atom.text, err = p.scanPlain(flow)
	}
	if err != nil {
		return nil, err
	}
	return atom, nil
}

// finishAtom turns an atom that is not a key into a node. outer holds further
// properties of the node, from a line of their own.
func (p *yamlParser) finishAtom(atom *yamlAtom, outer yamlProps) (Node, error) {
	if atom.node != nil {
		if !outer.empty() {
			if atom.alias {
				return nil, errorAt(outer.loc, "an alias cannot have an anchor or a tag")
			}
			if _, err := mergeProps(outer, atom.props); err != nil {
				return nil, err
			}
			if err := checkCollectionTag(outer, atom.node); err != nil {
				return nil, err
			}
			outer.define(atom.node)
		}
		return atom.node, nil
	}
	props, err := mergeProps(outer, atom.props)
	if err != nil {
		return nil, err
	}
	return p.finishScalar(atom.text, props)
}

// finishScalar turns scalar text into a typed node and defines its anchor.
func (p *yamlParser) finishScalar(text yamlText, props yamlProps) (Node, error) {
	value, err := text.typed(props.tag)
	if err != nil {
		return nil, err
	}
	if _, ok := value.(string); !ok {
		// A tag can give quoted text another type; its quotes are not part of it.
		text.raw = text.value
	}
	node, err := p.newScalar(value, text.raw, text.loc)
	if err != nil {
		return nil, err
	}
	props.define(node)
	return node, nil
}

// yamlKey is a mapping key, or the merge indicator.
type yamlKey struct {
	node  *ScalarNode
	merge bool
}

func (p *yamlParser) keyFromAtom(atom *yamlAtom) (yamlKey, error) {
	node, err := p.finishAtom(atom, yamlProps{})
	if err != nil {
		return yamlKey{}, err
	}
	merge := atom.props.tag == yamlTagPrefix+"merge" || atom.plain() && atom.text.value == "<<" && atom.props.tag == ""
	return p.keyFromNode(node, merge)
}

// keyFromNode turns a node into a mapping key. Keys are strings in JSON, so a
// key such as 200 is its source text whatever type it would have as a value.
func (p *yamlParser) keyFromNode(node Node, merge bool) (yamlKey, error) {
	scalar, ok := node.(*ScalarNode)
	if !ok {
		return yamlKey{}, errorAt(node.GetSourceLocation(), "a mapping or sequence cannot be a mapping key")
	}
	if _, ok := scalar.Value.(string); ok {
		return yamlKey{node: scalar, merge: merge}, nil
	}
	if scalar.Raw == "" {
		return yamlKey{}, errorAt(scalar.SourceLocation, "missing mapping key; write \"\" for an empty one")
	}
	// The scalar may also be an anchor's node, which must keep its type.
	key, err := p.newScalar(scalar.Raw, scalar.Raw, scalar.SourceLocation)
	return yamlKey{node: key}, err
}

// yamlMerges collects a mapping's merge keys until all of its entries are known.
type yamlMerges struct {
	sources []*MapNode
	// index is where the first merge key was, and so where the merged entries go.
	index int
}

// addEntry adds an entry to node, or to merges if the key is a merge key.
func (p *yamlParser) addEntry(node *MapNode, merges *yamlMerges, key yamlKey, value Node) error {
	if !key.merge {
		return p.appendEntry(node, key.node, value)
	}
	if len(merges.sources) == 0 {
		merges.index = len(node.Entries)
	}
	items := []Node{value}
	if seq, ok := value.(*SequenceNode); ok {
		items = seq.Items
	}
	for _, item := range items {
		source, ok := item.(*MapNode)
		if !ok {
			return errorAt(item.GetSourceLocation(), "the value of a merge key (<<) must be a mapping or a list of mappings; quote the key if it is not a merge")
		}
		merges.sources = append(merges.sources, source)
	}
	return nil
}

// applyMerges adds the merged entries to node. An entry of the mapping itself
// wins over a merged one, and an earlier source wins over a later one.
func (p *yamlParser) applyMerges(node *MapNode, merges yamlMerges) error {
	if len(merges.sources) == 0 {
		return nil
	}
	seen := make(map[any]bool, len(node.Entries))
	for _, e := range node.Entries {
		seen[e.Key.Value] = true
	}
	merged := &MapNode{Entries: append([]MapEntry(nil), node.Entries[:merges.index]...)}
	for _, source := range merges.sources {
		added := len(merged.Entries)
		for _, e := range source.Entries {
			if !seen[e.Key.Value] {
				if err := p.appendEntry(merged, e.Key, e.Value); err != nil {
					return err
				}
			}
		}
		for _, e := range merged.Entries[added:] {
			seen[e.Key.Value] = true
		}
	}
	node.Entries = append(merged.Entries, node.Entries[merges.index:]...)
	return nil
}

// yamlTagPrefix is the prefix "!!" stands for unless a %TAG directive says
// otherwise.
const yamlTagPrefix = "tag:yaml.org,2002:"

// parseProps parses the anchor and tag at the cursor, if any, and the
// separation behind them. In block context that does not include line breaks.
func (p *yamlParser) parseProps(flow bool) (yamlProps, error) {
	var props yamlProps
	for p.cur() == '&' || p.cur() == '!' {
		next := yamlProps{loc: p.loc()}
		if p.cur() == '&' {
			name, err := p.scanAnchorName()
			if err != nil {
				return yamlProps{}, err
			}
			if err := p.account(scalarNodeCost(name)); err != nil {
				return yamlProps{}, err
			}
			next.anchor = &yamlAnchor{}
			p.anchors[name] = next.anchor
		} else {
			tag, err := p.scanTag(flow)
			if err != nil {
				return yamlProps{}, err
			}
			next.tag = tag
		}
		if !p.separatorAt(0) && (!flow || !isFlowIndicator(p.cur())) {
			return yamlProps{}, p.errorf("expected whitespace after the anchor or tag")
		}
		var err error
		if props, err = mergeProps(props, next); err != nil {
			return yamlProps{}, err
		}
		if flow {
			p.skipSeparation()
		} else {
			p.skipBlanks()
		}
	}
	return props, nil
}

// mergeProps combines two sets of properties of the same node.
func mergeProps(a, b yamlProps) (yamlProps, error) {
	if a.empty() {
		return b, nil
	}
	if a.anchor != nil && b.anchor != nil {
		return yamlProps{}, errorAt(b.loc, "a node cannot have more than one anchor")
	}
	if a.tag != "" && b.tag != "" {
		return yamlProps{}, errorAt(b.loc, "a node cannot have more than one tag")
	}
	if a.anchor == nil {
		a.anchor = b.anchor
	}
	if a.tag == "" {
		a.tag = b.tag
	}
	return a, nil
}

// define makes node the target of the properties' anchor, if there is one.
func (p yamlProps) define(node Node) {
	if p.anchor != nil {
		p.anchor.node = node
	}
}

// startCollection charges a collection to the memory budget and checks its tag.
func (p *yamlParser) startCollection(props yamlProps, kind string) error {
	if err := p.account(nodeOverheadBytes); err != nil {
		return err
	}
	if props.tag == "" || props.tag == "!" || props.tag == yamlTagPrefix+kind {
		return nil
	}
	return unsupportedTagError(props.tag, props.loc, "a "+map[string]string{"map": "mapping", "seq": "sequence"}[kind])
}

// checkCollectionTag checks the tag of a collection that is already parsed.
func checkCollectionTag(props yamlProps, node Node) error {
	kind, noun := "map", "a mapping"
	if _, ok := node.(*SequenceNode); ok {
		kind, noun = "seq", "a sequence"
	}
	if props.tag == "" || props.tag == "!" || props.tag == yamlTagPrefix+kind {
		return nil
	}
	return unsupportedTagError(props.tag, props.loc, noun)
}
