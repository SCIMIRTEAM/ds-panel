// Package htmlx is a small standard-library HTML tokenizer that exposes the
// subset of the streaming tokenizer API the cloud module page parser needs.
package htmlx

import (
	"html"
	"io"
	"strings"
)

// TokenType classifies one token.
type TokenType int

const (
	ErrorToken TokenType = iota
	TextToken
	StartTagToken
	EndTagToken
	SelfClosingTagToken
	CommentToken
	DoctypeToken
)

// Attribute is one name/value pair of a tag.
type Attribute struct {
	Key string
	Val string
}

// Token is one tokenizer result.
type Token struct {
	Type TokenType
	Data string
	Attr []Attribute
}

// Tokenizer walks a document once.
type Tokenizer struct {
	src  string
	pos  int
	raw  string
	err  error
	tok  Token
	read bool
}

// NewTokenizer reads the whole document. The parser rejects incomplete pages,
// so a truncated body must never be repaired into a valid tree.
func NewTokenizer(r io.Reader) *Tokenizer {
	data, err := io.ReadAll(io.LimitReader(r, 4<<20))
	return &Tokenizer{src: string(data), err: err}
}

// Err reports why the tokenizer stopped.
func (z *Tokenizer) Err() error { return z.err }

// Token returns the token produced by the last Next call.
func (z *Tokenizer) Token() Token { return z.tok }

// Next advances to the next token.
func (z *Tokenizer) Next() TokenType {
	z.read = false
	if z.err != nil {
		z.tok = Token{Type: ErrorToken}
		return ErrorToken
	}
	if z.raw != "" {
		name := z.raw
		z.raw = ""
		// Raw text runs up to the element's own closing tag, which the next
		// call tokenizes as a normal end tag.
		lower := strings.ToLower(z.src[z.pos:])
		off := 0
		for {
			idx := strings.Index(lower[off:], "</"+name)
			if idx < 0 {
				z.err = io.ErrUnexpectedEOF
				z.tok = Token{Type: ErrorToken}
				return ErrorToken
			}
			idx += off
			after := z.pos + idx + len("</") + len(name)
			if after >= len(z.src) || isTagSpace(z.src[after]) || z.src[after] == '>' || z.src[after] == '/' {
				text := z.src[z.pos : z.pos+idx]
				z.pos += idx
				data := text
				if name == "textarea" || name == "title" {
					data = html.UnescapeString(text)
				}
				z.tok = Token{Type: TextToken, Data: data}
				return TextToken
			}
			off = idx + 2
		}
	}
	if z.pos >= len(z.src) {
		z.err = io.EOF
		z.tok = Token{Type: ErrorToken}
		return ErrorToken
	}
	if z.src[z.pos] != '<' {
		idx := strings.IndexByte(z.src[z.pos:], '<')
		if idx < 0 {
			idx = len(z.src) - z.pos
		}
		text := z.src[z.pos : z.pos+idx]
		z.pos += idx
		z.tok = Token{Type: TextToken, Data: html.UnescapeString(text)}
		return TextToken
	}
	rest := z.src[z.pos:]
	switch {
	case strings.HasPrefix(rest, "<!--"):
		end := strings.Index(rest, "-->")
		if end < 0 {
			z.err = io.ErrUnexpectedEOF
			z.tok = Token{Type: ErrorToken}
			return ErrorToken
		}
		z.pos += end + 3
		z.tok = Token{Type: CommentToken, Data: rest[4:end]}
		return CommentToken
	case strings.HasPrefix(rest, "<!"), strings.HasPrefix(rest, "<?"):
		end := strings.IndexByte(rest, '>')
		if end < 0 {
			z.err = io.ErrUnexpectedEOF
			z.tok = Token{Type: ErrorToken}
			return ErrorToken
		}
		z.pos += end + 1
		z.tok = Token{Type: DoctypeToken}
		return DoctypeToken
	}
	closing := strings.HasPrefix(rest, "</")
	i := z.pos + 1
	if closing {
		i++
	}
	start := i
	for i < len(z.src) && !isTagSpace(z.src[i]) && z.src[i] != '>' && z.src[i] != '/' {
		i++
	}
	name := strings.ToLower(z.src[start:i])
	if name == "" {
		// A stray "<" is text, exactly like a browser treats it.
		z.pos++
		z.tok = Token{Type: TextToken, Data: "<"}
		return TextToken
	}
	var attrs []Attribute
	selfClosing := false
	for {
		for i < len(z.src) && isTagSpace(z.src[i]) {
			i++
		}
		if i >= len(z.src) {
			z.err = io.ErrUnexpectedEOF
			z.tok = Token{Type: ErrorToken}
			return ErrorToken
		}
		if z.src[i] == '>' {
			i++
			break
		}
		if z.src[i] == '/' {
			if i+1 < len(z.src) && z.src[i+1] == '>' {
				selfClosing = true
				i += 2
				break
			}
			i++
			continue
		}
		keyStart := i
		for i < len(z.src) && !isTagSpace(z.src[i]) && z.src[i] != '=' && z.src[i] != '>' && z.src[i] != '/' {
			i++
		}
		key := strings.ToLower(z.src[keyStart:i])
		val := ""
		for i < len(z.src) && isTagSpace(z.src[i]) {
			i++
		}
		if i < len(z.src) && z.src[i] == '=' {
			i++
			for i < len(z.src) && isTagSpace(z.src[i]) {
				i++
			}
			if i < len(z.src) && (z.src[i] == '"' || z.src[i] == '\'') {
				quote := z.src[i]
				i++
				end := strings.IndexByte(z.src[i:], quote)
				if end < 0 {
					z.err = io.ErrUnexpectedEOF
					z.tok = Token{Type: ErrorToken}
					return ErrorToken
				}
				val = z.src[i : i+end]
				i += end + 1
			} else {
				valStart := i
				for i < len(z.src) && !isTagSpace(z.src[i]) && z.src[i] != '>' {
					i++
				}
				val = z.src[valStart:i]
			}
		}
		if key != "" {
			attrs = append(attrs, Attribute{Key: key, Val: html.UnescapeString(val)})
		}
	}
	z.pos = i
	if closing {
		z.tok = Token{Type: EndTagToken, Data: name}
		return EndTagToken
	}
	if !selfClosing {
		switch name {
		case "script", "style", "textarea", "title":
			z.raw = name
		}
		z.tok = Token{Type: StartTagToken, Data: name, Attr: attrs}
		return StartTagToken
	}
	z.tok = Token{Type: SelfClosingTagToken, Data: name, Attr: attrs}
	return SelfClosingTagToken
}

func isTagSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}
