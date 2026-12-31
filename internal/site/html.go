package site

import (
	"bytes"
	"html"
	"regexp"
	"strings"
)

var (
	htmlLangPattern  = regexp.MustCompile(`<html\b([^>]*?)\blang="[^"]*"`)
	htmlTitlePattern = regexp.MustCompile(`<title>[^<]*</title>`)
	htmlIconPattern  = regexp.MustCompile(`<link\b[^>]*\brel="icon"[^>]*>`)
)

// InjectHTML returns a copy of index HTML with escaped site language, title,
// SEO metadata (description/keywords), and custom favicon injected.
func InjectHTML(index []byte, s Settings) []byte {
	out := append([]byte(nil), index...)

	lang := s.Language
	if lang != "zh-CN" && lang != "zh-TW" {
		lang = DefaultLanguage
	}
	out = htmlLangPattern.ReplaceAll(out, []byte(`<html${1}lang="`+html.EscapeString(lang)+`"`))

	title := strings.TrimSpace(s.SEOTitle)
	if title == "" {
		title = strings.TrimSpace(s.Name)
	}
	if title == "" {
		title = DefaultName
	}
	escapedTitle := `<title>` + html.EscapeString(title) + `</title>`

	var metaBuf strings.Builder
	desc := strings.TrimSpace(s.SEODescription)
	if desc == "" {
		desc = strings.TrimSpace(s.Description)
	}
	if desc == "" {
		desc = strings.TrimSpace(s.Subtitle)
	}
	if desc != "" {
		desc = strings.ReplaceAll(desc, "\r\n", " ")
		desc = strings.ReplaceAll(desc, "\n", " ")
		metaBuf.WriteString("\n    <meta name=\"description\" content=\"")
		metaBuf.WriteString(html.EscapeString(strings.TrimSpace(desc)))
		metaBuf.WriteString("\" />")
	}
	if kw := strings.TrimSpace(s.SEOKeywords); kw != "" {
		kw = strings.ReplaceAll(kw, "\r\n", " ")
		kw = strings.ReplaceAll(kw, "\n", " ")
		metaBuf.WriteString("\n    <meta name=\"keywords\" content=\"")
		metaBuf.WriteString(html.EscapeString(strings.TrimSpace(kw)))
		metaBuf.WriteString("\" />")
	}

	if loc := htmlTitlePattern.FindIndex(out); loc != nil {
		replacement := escapedTitle + metaBuf.String()
		var next bytes.Buffer
		next.Grow(len(out) + len(replacement))
		next.Write(out[:loc[0]])
		next.WriteString(replacement)
		next.Write(out[loc[1]:])
		out = next.Bytes()
	} else if idx := bytes.Index(out, []byte("</head>")); idx >= 0 {
		injection := "    " + escapedTitle + metaBuf.String() + "\n  "
		var next bytes.Buffer
		next.Grow(len(out) + len(injection))
		next.Write(out[:idx])
		next.WriteString(injection)
		next.Write(out[idx:])
		out = next.Bytes()
	}

	if strings.HasPrefix(s.Favicon, "/site-assets/favicon?v=") {
		iconTag := `<link rel="icon" href="` + html.EscapeString(s.Favicon) + `" />`
		if loc := htmlIconPattern.FindIndex(out); loc != nil {
			var next bytes.Buffer
			next.Grow(len(out) + len(iconTag))
			next.Write(out[:loc[0]])
			next.WriteString(iconTag)
			next.Write(out[loc[1]:])
			out = next.Bytes()
		}
	}

	return out
}
