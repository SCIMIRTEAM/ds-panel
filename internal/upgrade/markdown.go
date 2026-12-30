package upgrade

import (
	"net/url"
	"strings"
)

const MaxReleaseNotesBytes = 64 << 10

// NoteSpan represents a single safe inline node within a release notes block.
// Raw HTML is never represented as executable markup; it is always plain text.
type NoteSpan struct {
	Kind string `json:"kind"` // "text" | "bold" | "italic" | "code" | "link"
	Text string `json:"text"`
	Href string `json:"href,omitempty"`
}

// NoteBlock represents a single safe block node in parsed release notes.
type NoteBlock struct {
	Kind  string       `json:"kind"` // "heading" | "paragraph" | "list" | "code" | "quote" | "hr"
	Level int          `json:"level,omitempty"`
	Spans []NoteSpan   `json:"spans,omitempty"`
	Items [][]NoteSpan `json:"items,omitempty"`
	Code  string       `json:"code,omitempty"`
}

// SafeReleaseLink validates a Markdown link URL for release notes rendering.
// Only absolute http:// and https:// URLs with a valid host are allowed.
func SafeReleaseLink(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 1024 || strings.ContainsAny(s, "\r\n\t\x00 ") {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "https" && scheme != "http") || u.Hostname() == "" || u.User != nil {
		return "", false
	}
	return u.String(), true
}

// ParseReleaseNotes converts untrusted Markdown release notes into a bounded,
// XSS-safe structured AST. Raw HTML tags are treated as literal text and unsafe
// link schemes (javascript:, data:, vbscript:, etc.) are downgraded to plain text.
func ParseReleaseNotes(md string) []NoteBlock {
	if len(md) > MaxReleaseNotesBytes {
		md = md[:MaxReleaseNotesBytes]
	}
	md = strings.ReplaceAll(md, "\r\n", "\n")
	md = strings.ReplaceAll(md, "\r", "\n")
	lines := strings.Split(md, "\n")

	var blocks []NoteBlock
	var para []string
	var listItems [][]NoteSpan
	var quoteLines []string

	flushPara := func() {
		if len(para) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(para, " "))
		para = nil
		if text != "" {
			blocks = append(blocks, NoteBlock{Kind: "paragraph", Spans: parseInlineSpans(text)})
		}
	}
	flushList := func() {
		if len(listItems) == 0 {
			return
		}
		blocks = append(blocks, NoteBlock{Kind: "list", Items: listItems})
		listItems = nil
	}
	flushQuote := func() {
		if len(quoteLines) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(quoteLines, " "))
		quoteLines = nil
		if text != "" {
			blocks = append(blocks, NoteBlock{Kind: "quote", Spans: parseInlineSpans(text)})
		}
	}
	flushAll := func() {
		flushPara()
		flushList()
		flushQuote()
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "```") {
			flushAll()
			var codeLines []string
			for i++; i < len(lines); i++ {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
					break
				}
				codeLines = append(codeLines, lines[i])
			}
			blocks = append(blocks, NoteBlock{Kind: "code", Code: strings.Join(codeLines, "\n")})
			continue
		}

		if trimmed == "" {
			flushAll()
			continue
		}

		if trimmed == "---" || trimmed == "***" || trimmed == "___" {
			flushAll()
			blocks = append(blocks, NoteBlock{Kind: "hr"})
			continue
		}

		if lvl, text, ok := parseHeading(trimmed); ok {
			flushAll()
			blocks = append(blocks, NoteBlock{Kind: "heading", Level: lvl, Spans: parseInlineSpans(text)})
			continue
		}

		if item, ok := parseListItem(trimmed); ok {
			flushPara()
			flushQuote()
			listItems = append(listItems, parseInlineSpans(item))
			continue
		}

		if strings.HasPrefix(trimmed, ">") {
			flushPara()
			flushList()
			quoteLines = append(quoteLines, strings.TrimSpace(strings.TrimPrefix(trimmed, ">")))
			continue
		}

		flushList()
		flushQuote()
		para = append(para, trimmed)
	}
	flushAll()
	return blocks
}

func parseHeading(line string) (int, string, bool) {
	hashes := 0
	for hashes < len(line) && hashes < 6 && line[hashes] == '#' {
		hashes++
	}
	if hashes == 0 || hashes >= len(line) || line[hashes] != ' ' {
		return 0, "", false
	}
	text := strings.TrimSpace(line[hashes+1:])
	if text == "" {
		return 0, "", false
	}
	// Map headings into h2-h4 so release notes never overshadow the page h1.
	level := hashes + 1
	if level < 2 {
		level = 2
	}
	if level > 4 {
		level = 4
	}
	return level, text, true
}

func parseListItem(line string) (string, bool) {
	if len(line) >= 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && line[1] == ' ' {
		return strings.TrimSpace(line[2:]), true
	}
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(line) && (line[i] == '.' || line[i] == ')') && line[i+1] == ' ' {
		return strings.TrimSpace(line[i+2:]), true
	}
	return "", false
}

func parseInlineSpans(s string) []NoteSpan {
	var spans []NoteSpan
	var buf strings.Builder
	flushText := func() {
		if buf.Len() > 0 {
			spans = append(spans, NoteSpan{Kind: "text", Text: buf.String()})
			buf.Reset()
		}
	}

	for i := 0; i < len(s); {
		// Inline code: `...`
		if s[i] == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end > 0 {
				flushText()
				spans = append(spans, NoteSpan{Kind: "code", Text: s[i+1 : i+1+end]})
				i += end + 2
				continue
			}
		}
		// Bold: **...**
		if i+1 < len(s) && s[i] == '*' && s[i+1] == '*' {
			if end := strings.Index(s[i+2:], "**"); end > 0 {
				flushText()
				spans = append(spans, NoteSpan{Kind: "bold", Text: s[i+2 : i+2+end]})
				i += end + 4
				continue
			}
		}
		// Link: [label](url)
		if s[i] == '[' {
			closeBracket := strings.IndexByte(s[i+1:], ']')
			if closeBracket > 0 && i+1+closeBracket+1 < len(s) && s[i+1+closeBracket+1] == '(' {
				urlStart := i + 1 + closeBracket + 2
				closeParen := strings.IndexByte(s[urlStart:], ')')
				if closeParen >= 0 {
					label := s[i+1 : i+1+closeBracket]
					rawURL := s[urlStart : urlStart+closeParen]
					flushText()
					if safeURL, ok := SafeReleaseLink(rawURL); ok {
						spans = append(spans, NoteSpan{Kind: "link", Text: label, Href: safeURL})
					} else {
						// Unsafe URL scheme (e.g. javascript:, data:): downgrade to inert text.
						spans = append(spans, NoteSpan{Kind: "text", Text: label})
					}
					i = urlStart + closeParen + 1
					continue
				}
			}
		}
		// Italic: *...*
		if s[i] == '*' {
			if end := strings.IndexByte(s[i+1:], '*'); end > 0 {
				flushText()
				spans = append(spans, NoteSpan{Kind: "italic", Text: s[i+1 : i+1+end]})
				i += end + 2
				continue
			}
		}
		buf.WriteByte(s[i])
		i++
	}
	flushText()
	return spans
}
