package parser

import (
	"strings"
)

type jsonParser struct {
	cursor
}

func loadJSON(file string, data []byte, opts ...Option) (Node, error) {
	c, err := newCursor(file, data, opts)
	if err != nil {
		return nil, err
	}
	p := &jsonParser{cursor: c}
	p.skipWhitespace()
	if p.eof() {
		return nil, p.errorf("empty document")
	}
	node, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	p.skipWhitespace()
	if !p.eof() {
		return nil, p.errorf("unexpected trailing data")
	}
	return node, nil
}

func (p *jsonParser) parseValue() (Node, error) {
	p.skipWhitespace()
	if p.eof() {
		return nil, p.errorf("unexpected end of input")
	}
	switch p.cur() {
	case '{':
		return p.parseObject()
	case '[':
		return p.parseArray()
	case '"':
		return p.parseString()
	default:
		return p.parseLiteral()
	}
}

func (p *jsonParser) parseObject() (*MapNode, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	if err := p.account(nodeOverheadBytes); err != nil {
		return nil, err
	}
	node := &MapNode{SourceLocation: p.loc()}
	p.advance()
	p.skipWhitespace()
	if p.cur() == '}' {
		p.advance()
		return node, nil
	}
	for {
		p.skipWhitespace()
		if p.eof() {
			return nil, p.errorf("unterminated object")
		}
		if p.cur() != '"' {
			return nil, p.errorf("object key must be a string")
		}
		key, err := p.parseString()
		if err != nil {
			return nil, err
		}
		p.skipWhitespace()
		if p.cur() != ':' {
			return nil, p.errorf("expected ':' after object key")
		}
		p.advance()
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		if err := p.appendEntry(node, key, value); err != nil {
			return nil, err
		}
		p.skipWhitespace()
		switch p.cur() {
		case '}':
			p.advance()
			return node, nil
		case ',':
			p.advance()
		default:
			return nil, p.errorf("expected ',' or '}' in object")
		}
	}
}

func (p *jsonParser) parseArray() (*SequenceNode, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	if err := p.account(nodeOverheadBytes); err != nil {
		return nil, err
	}
	node := &SequenceNode{SourceLocation: p.loc()}
	p.advance()
	p.skipWhitespace()
	if p.cur() == ']' {
		p.advance()
		return node, nil
	}
	for {
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		if err := p.appendItem(node, value); err != nil {
			return nil, err
		}
		p.skipWhitespace()
		switch p.cur() {
		case ']':
			p.advance()
			return node, nil
		case ',':
			p.advance()
		default:
			return nil, p.errorf("expected ',' or ']' in array")
		}
	}
}

// parseString parses the string literal at the cursor. The node's Raw is the
// whole token, including quotes and escapes.
func (p *jsonParser) parseString() (*ScalarNode, error) {
	loc := p.loc()
	start := p.pos
	p.advance()
	// Text between escapes is copied in runs; a string without any escape
	// shares the document's memory.
	var sb strings.Builder
	run := p.pos
	for !p.eof() {
		switch c := p.cur(); {
		case c == '"':
			text := p.src[run:p.pos]
			if sb.Len() > 0 {
				sb.WriteString(text)
				text = sb.String()
			}
			p.advance()
			return p.newScalar(text, p.src[start:p.pos], loc)
		case c == '\\':
			sb.WriteString(p.src[run:p.pos])
			if err := p.appendEscape(&sb); err != nil {
				return nil, err
			}
			run = p.pos
		case c < 0x20:
			return nil, p.errorf("invalid control character in string")
		default:
			p.advance()
		}
	}
	return nil, p.errorf("unterminated string")
}

// appendEscape decodes the escape sequence at the cursor, which is on its
// backslash, and moves past it.
func (p *jsonParser) appendEscape(sb *strings.Builder) error {
	if p.pos+1 >= len(p.src) {
		return p.errorf("unterminated string escape")
	}
	switch c := p.at(1); c {
	case '"', '\\', '/':
		sb.WriteByte(c)
	case 'b':
		sb.WriteByte('\b')
	case 'f':
		sb.WriteByte('\f')
	case 'n':
		sb.WriteByte('\n')
	case 'r':
		sb.WriteByte('\r')
	case 't':
		sb.WriteByte('\t')
	case 'u':
		r, size, ok := decodeUnicodeEscape(p.src[p.pos+2:])
		if !ok {
			return p.errorf("invalid unicode escape")
		}
		sb.WriteRune(r)
		p.advanceTo(p.pos + 2 + size)
		return nil
	default:
		return p.errorf("invalid escape sequence")
	}
	p.advanceTo(p.pos + 2)
	return nil
}

// parseLiteral parses true, false, null or a number. Any other token is an
// error rather than a string.
func (p *jsonParser) parseLiteral() (*ScalarNode, error) {
	loc := p.loc()
	start := p.pos
	for !p.eof() {
		c := p.cur()
		if isBlank(c) || isBreak(c) || c == ',' || c == ']' || c == '}' {
			break
		}
		p.advance()
	}
	raw := p.src[start:p.pos]
	var value any
	switch {
	case raw == "":
		return nil, p.errorf("expected literal value")
	case raw == "null":
	case raw == "true", raw == "false":
		value = raw == "true"
	case isValidJSONNumber(raw):
		value = numberValue(raw)
	default:
		return nil, errorAt(loc, "invalid JSON literal %q", abbreviate(raw))
	}
	return p.newScalar(value, raw, loc)
}

func (p *jsonParser) skipWhitespace() {
	for !p.eof() {
		switch c := p.cur(); {
		case isBlank(c):
			p.advance()
		case isBreak(c):
			p.skipBreak()
		default:
			return
		}
	}
}
