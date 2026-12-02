package parser

// isFlowIndicator reports whether c delimits flow collections and their
// entries. Plain scalars, anchors and tags inside one end there.
func isFlowIndicator(c byte) bool {
	switch c {
	case ',', '[', ']', '{', '}':
		return true
	}
	return false
}

// skipFlowSeparation skips whitespace, comments and line breaks inside the flow
// collection that was opened at open. Indentation has no meaning there, but the
// collection must be closed before the document ends.
func (p *yamlParser) skipFlowSeparation(open SourceLocation, kind string) error {
	p.skipSeparation()
	if p.atDocumentEnd() {
		return errorAt(open, "unterminated flow %s", kind)
	}
	return nil
}

// endFlowEntry moves past the "," behind a flow entry, if there is one. A comma
// may also follow the last entry.
func (p *yamlParser) endFlowEntry(open SourceLocation, kind string, closer byte) error {
	if err := p.skipFlowSeparation(open, kind); err != nil {
		return err
	}
	switch p.cur() {
	case ',':
		p.advance()
		return nil
	case closer:
		return nil
	}
	return p.errorf("expected ',' or %q in the flow %s that starts on line %d", closer, kind, open.Line)
}

// parseFlowSequence parses the [...] collection at the cursor.
func (p *yamlParser) parseFlowSequence(props yamlProps) (Node, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	open := p.loc()
	node := &SequenceNode{SourceLocation: open}
	if err := p.startCollection(props, "seq"); err != nil {
		return nil, err
	}
	p.advance()
	for {
		if err := p.skipFlowSeparation(open, "sequence"); err != nil {
			return nil, err
		}
		if p.cur() == ']' {
			p.advance()
			props.define(node)
			return node, nil
		}
		item, err := p.parseFlowItem(open)
		if err != nil {
			return nil, err
		}
		if err := p.appendItem(node, item); err != nil {
			return nil, err
		}
		if err := p.endFlowEntry(open, "sequence", ']'); err != nil {
			return nil, err
		}
	}
}

// parseFlowItem parses an item of the flow sequence opened at open. An item
// with the form "key: value" is a mapping with that single entry.
func (p *yamlParser) parseFlowItem(open SourceLocation) (Node, error) {
	start := p.loc()
	if p.atIndicator('?') {
		return p.parseFlowPair(open, start, nil)
	}
	atom, err := p.parseFlowAtom()
	if err != nil {
		return nil, err
	}
	if err := p.skipFlowSeparation(open, "sequence"); err != nil {
		return nil, err
	}
	if !p.atFlowValue(atom) {
		return p.finishAtom(atom, yamlProps{})
	}
	if p.line != start.Line {
		return nil, p.errorf("a mapping key must be on a single line")
	}
	return p.parseFlowPair(open, start, atom)
}

// parseFlowPair parses the single-entry mapping at start. key is its key if
// that has already been read; otherwise the cursor is on the "?" before it.
func (p *yamlParser) parseFlowPair(open, start SourceLocation, key *yamlAtom) (Node, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	if err := p.account(nodeOverheadBytes); err != nil {
		return nil, err
	}
	node := &MapNode{SourceLocation: start}
	var merges yamlMerges
	if err := p.parseFlowEntry(node, &merges, key, open, "sequence"); err != nil {
		return nil, err
	}
	return node, p.applyMerges(node, merges)
}

// parseFlowMapping parses the {...} collection at the cursor.
func (p *yamlParser) parseFlowMapping(props yamlProps) (Node, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	open := p.loc()
	node := &MapNode{SourceLocation: open}
	if err := p.startCollection(props, "map"); err != nil {
		return nil, err
	}
	p.advance()
	var merges yamlMerges
	for {
		if err := p.skipFlowSeparation(open, "mapping"); err != nil {
			return nil, err
		}
		if p.cur() == '}' {
			p.advance()
			if err := p.applyMerges(node, merges); err != nil {
				return nil, err
			}
			props.define(node)
			return node, nil
		}
		if err := p.parseFlowEntry(node, &merges, nil, open, "mapping"); err != nil {
			return nil, err
		}
		if err := p.endFlowEntry(open, "mapping", '}'); err != nil {
			return nil, err
		}
	}
}

// parseFlowEntry parses a "key: value", "? key : value" or "key" entry and adds
// it to node. key is the entry's key if it has already been read. open and kind
// describe the enclosing collection.
func (p *yamlParser) parseFlowEntry(node *MapNode, merges *yamlMerges, atom *yamlAtom, open SourceLocation, kind string) error {
	if atom == nil {
		if p.atIndicator('?') {
			p.advance()
			if err := p.skipFlowSeparation(open, kind); err != nil {
				return err
			}
		}
		var err error
		if atom, err = p.parseFlowAtom(); err != nil {
			return err
		}
		if err := p.skipFlowSeparation(open, kind); err != nil {
			return err
		}
	}
	key, err := p.keyFromAtom(atom)
	if err != nil {
		return err
	}
	value := yamlText{plain: true, loc: key.node.SourceLocation}
	if !p.atFlowValue(atom) {
		return p.addFlowEntry(node, merges, key, &yamlAtom{text: value})
	}
	p.advance() // ':'
	if err := p.skipFlowSeparation(open, kind); err != nil {
		return err
	}
	if c := p.cur(); c == ',' || c == ']' || c == '}' {
		return p.addFlowEntry(node, merges, key, &yamlAtom{text: value})
	}
	valueAtom, err := p.parseFlowAtom()
	if err != nil {
		return err
	}
	return p.addFlowEntry(node, merges, key, valueAtom)
}

func (p *yamlParser) addFlowEntry(node *MapNode, merges *yamlMerges, key yamlKey, atom *yamlAtom) error {
	value, err := p.finishAtom(atom, yamlProps{})
	if err != nil {
		return err
	}
	return p.addEntry(node, merges, key, value)
}

// parseFlowAtom parses the node at the cursor. The atom's scalar text is
// complete, unlike that of a plain scalar in block context.
func (p *yamlParser) parseFlowAtom() (*yamlAtom, error) {
	loc := p.loc()
	props, err := p.parseProps(true)
	if err != nil {
		return nil, err
	}
	switch c := p.cur(); {
	case c == ',' || c == ']' || c == '}' || c == ':' && p.flowSeparatorAt(1):
		if props.empty() {
			return nil, p.errorf("unexpected %q: a value or key is missing", c)
		}
		return &yamlAtom{text: yamlText{plain: true, loc: loc}, props: props}, nil
	case p.atDocumentEnd():
		// Only reachable behind properties; the caller reports the end.
		return &yamlAtom{text: yamlText{plain: true, loc: loc}, props: props}, nil
	}
	atom, err := p.parseAtom(props, true)
	if err != nil {
		return nil, err
	}
	if atom.plain() {
		err = p.foldPlain(&atom.text, true, 0)
	}
	return atom, err
}

// flowSeparatorAt reports whether the byte offset positions ahead ends a plain
// scalar in flow context.
func (p *yamlParser) flowSeparatorAt(offset int) bool {
	return p.separatorAt(offset) || isFlowIndicator(p.at(offset))
}

// atFlowValue reports whether the cursor is at the ":" between key and its
// value. As in JSON, the value may directly follow if the key is quoted or a
// flow collection; otherwise the ":" would be part of a plain scalar.
func (p *yamlParser) atFlowValue(key *yamlAtom) bool {
	if p.cur() != ':' {
		return false
	}
	jsonLike := !key.alias && !key.plain()
	return jsonLike || p.flowSeparatorAt(1)
}
