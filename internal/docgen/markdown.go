package docgen

import (
	"fmt"
	"html"
	"strings"
)

const (
	maxHeadingLevel    = 6
	fenceMarker        = "```"
	intraDocDelimBytes = 2
)

type linkResolver func(target string) string

// RenderMarkdownHTML renders a Markdown doc comment to clean, HTML-escaped HTML.
// Intra-doc links of the form [`Symbol`] are resolved via resolveLink when non-nil.
func RenderMarkdownHTML(docText string, resolveLink func(target string) string) string {
	if strings.TrimSpace(docText) == "" {
		return ""
	}

	normalized := strings.ReplaceAll(docText, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var out strings.Builder

	idx := 0
	for idx < len(lines) {
		trimmed := strings.TrimSpace(lines[idx])
		if trimmed == "" {
			idx++

			continue
		}

		idx = renderMarkdownBlock(&out, lines, idx, trimmed, resolveLink)
	}

	return out.String()
}

func renderMarkdownBlock(
	out *strings.Builder,
	lines []string,
	idx int,
	trimmed string,
	resolveLink linkResolver,
) int {
	if strings.HasPrefix(trimmed, fenceMarker) {
		return renderFencedCode(out, lines, idx)
	}

	if level, headingText, ok := parseHeading(trimmed); ok {
		fmt.Fprintf(out, "<h%d>%s</h%d>\n", level, renderInlineMarkdown(headingText, resolveLink), level)

		return idx + 1
	}

	if isHorizontalRule(trimmed) {
		out.WriteString("<hr>\n")

		return idx + 1
	}

	if strings.HasPrefix(trimmed, ">") {
		return renderBlockquote(out, lines, idx, resolveLink)
	}

	if _, ok := parseUnorderedListItem(trimmed); ok {
		return renderUnorderedList(out, lines, idx, resolveLink)
	}

	if _, ok := parseOrderedListItem(trimmed); ok {
		return renderOrderedList(out, lines, idx, resolveLink)
	}

	return renderParagraph(out, lines, idx, resolveLink)
}

func renderFencedCode(out *strings.Builder, lines []string, start int) int {
	lang := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[start]), fenceMarker))

	var codeLines []string

	idx := start + 1
	for idx < len(lines) {
		if strings.HasPrefix(strings.TrimSpace(lines[idx]), fenceMarker) {
			idx++

			break
		}

		codeLines = append(codeLines, lines[idx])
		idx++
	}

	if lang != "" {
		fmt.Fprintf(out, "<pre><code class=\"language-%s\">%s</code></pre>\n",
			html.EscapeString(lang), html.EscapeString(strings.Join(codeLines, "\n")))
	} else {
		fmt.Fprintf(out, "<pre><code>%s</code></pre>\n",
			html.EscapeString(strings.Join(codeLines, "\n")))
	}

	return idx
}

func renderBlockquote(out *strings.Builder, lines []string, start int, resolveLink linkResolver) int {
	var quoteLines []string

	idx := start
	for idx < len(lines) {
		trimmed := strings.TrimSpace(lines[idx])
		if !strings.HasPrefix(trimmed, ">") {
			break
		}

		body := strings.TrimPrefix(trimmed, ">")
		body = strings.TrimPrefix(body, " ")
		quoteLines = append(quoteLines, body)
		idx++
	}

	inner := RenderMarkdownHTML(strings.Join(quoteLines, "\n"), resolveLink)
	fmt.Fprintf(out, "<blockquote>\n%s</blockquote>\n", inner)

	return idx
}

func renderUnorderedList(out *strings.Builder, lines []string, start int, resolveLink linkResolver) int {
	out.WriteString("<ul>\n")

	idx := start
	for idx < len(lines) {
		item, ok := parseUnorderedListItem(strings.TrimSpace(lines[idx]))
		if !ok {
			break
		}

		fmt.Fprintf(out, "<li>%s</li>\n", renderInlineMarkdown(item, resolveLink))

		idx++
	}

	out.WriteString("</ul>\n")

	return idx
}

func renderOrderedList(out *strings.Builder, lines []string, start int, resolveLink linkResolver) int {
	out.WriteString("<ol>\n")

	idx := start
	for idx < len(lines) {
		item, ok := parseOrderedListItem(strings.TrimSpace(lines[idx]))
		if !ok {
			break
		}

		fmt.Fprintf(out, "<li>%s</li>\n", renderInlineMarkdown(item, resolveLink))

		idx++
	}

	out.WriteString("</ol>\n")

	return idx
}

func renderParagraph(out *strings.Builder, lines []string, start int, resolveLink linkResolver) int {
	var paraLines []string

	idx := start
	for idx < len(lines) {
		trimmed := strings.TrimSpace(lines[idx])
		if trimmed == "" || isBlockBoundary(trimmed) {
			break
		}

		paraLines = append(paraLines, trimmed)
		idx++
	}

	joined := strings.Join(paraLines, " ")
	fmt.Fprintf(out, "<p>%s</p>\n", renderInlineMarkdown(joined, resolveLink))

	return idx
}

func isBlockBoundary(trimmed string) bool {
	if strings.HasPrefix(trimmed, fenceMarker) || strings.HasPrefix(trimmed, ">") || isHorizontalRule(trimmed) {
		return true
	}

	if _, _, ok := parseHeading(trimmed); ok {
		return true
	}

	if _, ok := parseUnorderedListItem(trimmed); ok {
		return true
	}

	_, ok := parseOrderedListItem(trimmed)

	return ok
}

func parseHeading(trimmed string) (int, string, bool) {
	level := 0
	for level < len(trimmed) && level < maxHeadingLevel && trimmed[level] == '#' {
		level++
	}

	if level == 0 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, "", false
	}

	text := strings.TrimSpace(trimmed[level+1:])
	text = strings.TrimRight(text, "#")
	text = strings.TrimSpace(text)

	return level, text, true
}

func isHorizontalRule(trimmed string) bool {
	const minRuleChars = 3

	compact := strings.ReplaceAll(trimmed, " ", "")
	if len(compact) < minRuleChars {
		return false
	}

	first := compact[0]
	if first != '-' && first != '*' && first != '_' {
		return false
	}

	for idx := 1; idx < len(compact); idx++ {
		if compact[idx] != first {
			return false
		}
	}

	return true
}

func parseUnorderedListItem(trimmed string) (string, bool) {
	for _, prefix := range []string{"- ", "* ", "+ "} {
		if rest, ok := strings.CutPrefix(trimmed, prefix); ok {
			return strings.TrimSpace(rest), true
		}
	}

	return "", false
}

func parseOrderedListItem(trimmed string) (string, bool) {
	idx := 0
	for idx < len(trimmed) && trimmed[idx] >= '0' && trimmed[idx] <= '9' {
		idx++
	}

	if idx == 0 || idx+1 >= len(trimmed) {
		return "", false
	}

	if (trimmed[idx] == '.' || trimmed[idx] == ')') && trimmed[idx+1] == ' ' {
		return strings.TrimSpace(trimmed[idx+2:]), true
	}

	return "", false
}

func renderInlineMarkdown(text string, resolveLink linkResolver) string {
	var out strings.Builder

	idx := 0
	for idx < len(text) {
		if next, handled := tryRenderInlineToken(&out, text, idx, resolveLink); handled {
			idx = next

			continue
		}

		out.WriteString(html.EscapeString(text[idx : idx+1]))

		idx++
	}

	return out.String()
}

func tryRenderInlineToken(out *strings.Builder, text string, idx int, resolveLink linkResolver) (int, bool) {
	if strings.HasPrefix(text[idx:], "[`") {
		return tryRenderIntraDocLink(out, text, idx, resolveLink)
	}

	if text[idx] == '`' {
		return tryRenderInlineCode(out, text, idx)
	}

	if text[idx] == '[' {
		return tryRenderMarkdownLink(out, text, idx, resolveLink)
	}

	if strings.HasPrefix(text[idx:], "**") || strings.HasPrefix(text[idx:], "__") {
		return tryRenderDelimited(out, text, idx, text[idx:idx+2], "strong", resolveLink)
	}

	if text[idx] == '*' {
		return tryRenderDelimited(out, text, idx, "*", "em", resolveLink)
	}

	if text[idx] == '_' && isUnderscoreEmphasisStart(text, idx) {
		return tryRenderUnderscoreItalic(out, text, idx, resolveLink)
	}

	return idx, false
}

func tryRenderIntraDocLink(out *strings.Builder, text string, idx int, resolveLink linkResolver) (int, bool) {
	afterOpen := text[idx+2:]

	target, _, ok := strings.Cut(afterOpen, "`]")
	if !ok || strings.TrimSpace(target) == "" {
		return idx, false
	}

	trimmedTarget := strings.TrimSpace(target)
	anchor := defaultIntraDocAnchor(trimmedTarget)

	if resolveLink != nil {
		if resolved := resolveLink(trimmedTarget); resolved != "" {
			anchor = resolved
		}
	}

	fmt.Fprintf(out, `<a href="#%s"><code>%s</code></a>`,
		html.EscapeString(anchor), html.EscapeString(trimmedTarget))

	return idx + intraDocDelimBytes + len(target) + intraDocDelimBytes, true
}

func defaultIntraDocAnchor(target string) string {
	anchor := target
	if _, afterDot, found := strings.CutLast(target, "."); found {
		anchor = afterDot
	}

	return "sym-" + sanitizeAnchorSegment(anchor)
}

func tryRenderInlineCode(out *strings.Builder, text string, idx int) (int, bool) {
	endRel := strings.IndexByte(text[idx+1:], '`')
	if endRel < 0 {
		return idx, false
	}

	code := text[idx+1 : idx+1+endRel]
	fmt.Fprintf(out, "<code>%s</code>", html.EscapeString(code))

	return idx + 1 + endRel + 1, true
}

func tryRenderMarkdownLink(out *strings.Builder, text string, idx int, resolveLink linkResolver) (int, bool) {
	closeBracket := strings.IndexByte(text[idx+1:], ']')
	if closeBracket < 0 {
		return idx, false
	}

	labelEnd := idx + 1 + closeBracket
	if labelEnd+1 >= len(text) || text[labelEnd+1] != '(' {
		return idx, false
	}

	closeParen := strings.IndexByte(text[labelEnd+2:], ')')
	if closeParen < 0 {
		return idx, false
	}

	label := text[idx+1 : labelEnd]
	rawURL := strings.TrimSpace(text[labelEnd+2 : labelEnd+2+closeParen])
	nextIdx := labelEnd + 2 + closeParen + 1

	renderedLabel := renderInlineMarkdown(label, resolveLink)
	if !isSafeLinkURL(rawURL) {
		out.WriteString(renderedLabel)

		return nextIdx, true
	}

	fmt.Fprintf(out, `<a href="%s">%s</a>`, html.EscapeString(rawURL), renderedLabel)

	return nextIdx, true
}

func isSafeLinkURL(rawURL string) bool {
	if rawURL == "" {
		return false
	}

	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "#") ||
		strings.HasPrefix(lower, "/") ||
		strings.HasPrefix(lower, "./") ||
		strings.HasPrefix(lower, "../") {
		return true
	}

	// Relative paths without any scheme colon are safe; disallow unknown schemes like javascript: or data:.
	return !strings.Contains(lower, ":")
}

func tryRenderDelimited(
	out *strings.Builder,
	text string,
	idx int,
	delim, tag string,
	resolveLink linkResolver,
) (int, bool) {
	dLen := len(delim)
	rest := text[idx+dLen:]

	if rest == "" || rest[0] == ' ' {
		return idx, false
	}

	endRel := strings.Index(rest, delim)
	if endRel <= 0 {
		return idx, false
	}

	inner := rest[:endRel]
	if strings.HasSuffix(inner, " ") {
		return idx, false
	}

	fmt.Fprintf(out, "<%s>%s</%s>", tag, renderInlineMarkdown(inner, resolveLink), tag)

	return idx + dLen + endRel + dLen, true
}

func isUnderscoreEmphasisStart(text string, idx int) bool {
	if idx > 0 && isWordByte(text[idx-1]) {
		return false
	}

	return idx+1 < len(text) && text[idx+1] != ' ' && text[idx+1] != '_'
}

func tryRenderUnderscoreItalic(out *strings.Builder, text string, idx int, resolveLink linkResolver) (int, bool) {
	rest := text[idx+1:]

	for search := range len(rest) {
		if rest[search] != '_' {
			continue
		}

		afterIdx := idx + 1 + search + 1
		if afterIdx < len(text) && isWordByte(text[afterIdx]) {
			continue
		}

		inner := rest[:search]
		if inner == "" || strings.HasSuffix(inner, " ") {
			return idx, false
		}

		fmt.Fprintf(out, "<em>%s</em>", renderInlineMarkdown(inner, resolveLink))

		return afterIdx, true
	}

	return idx, false
}

func isWordByte(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
}
