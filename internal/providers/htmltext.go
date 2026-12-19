package providers

import (
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	"github.com/HMarzban/macup/internal/state"
)

const (
	htmlMaxInputBytes  = 256 * 1024
	htmlMaxOutputBytes = 16 * 1024
	htmlMaxLines       = 200
	htmlMaxTagBytes    = 4 * 1024
)

var htmlKnownTags = map[string]bool{
	"p": true, "br": true, "hr": true, "div": true, "span": true,
	"section": true, "article": true, "header": true, "footer": true, "main": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "li": true, "blockquote": true,
	"pre": true, "code": true, "a": true, "strong": true, "b": true,
	"em": true, "i": true, "img": true, "table": true, "tr": true,
	"td": true, "th": true, "head": true, "body": true, "html": true,
	"script": true, "style": true, "noscript": true, "svg": true,
	"iframe": true, "object": true, "embed": true, "template": true, "details": true, "summary": true,
}

var htmlDropSubtreeTags = map[string]bool{
	"head": true, "script": true, "style": true, "noscript": true,
	"svg": true, "iframe": true, "object": true, "embed": true, "template": true,
}

func looksLikeHTML(s string) bool {
	for i := 0; i < len(s)-2; i++ {
		if s[i] != '<' {
			continue
		}
		j := i + 1
		if j < len(s) && s[j] == '/' {
			j++
		}
		start := j
		for j < len(s) && j-start < 16 && ((s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= '0' && s[j] <= '9')) {
			j++
		}
		if j > start && j < len(s) && (s[j] == '>' || s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r' || s[j] == '/') {
			if htmlKnownTags[strings.ToLower(s[start:j])] {
				return true
			}
		}
	}
	return false
}

// HTMLToPlainText converts bounded untrusted HTML (or plain text / Markdown when forcePlain is true
// or no HTML tags are detected) into clean terminal-safe plain text.
// Security order: HTML entities are decoded BEFORE final CWE-150 SanitizeMultilineText so
// entity-encoded ANSI/OSC/Bidi escapes (e.g. `&#x1b;[2J`) are neutralized unconditionally.
func HTMLToPlainText(src string, forcePlain bool) (text string, truncated bool) {
	if len(src) > htmlMaxInputBytes {
		src = truncateUTF8(src, htmlMaxInputBytes)
		truncated = true
	}
	if forcePlain || !looksLikeHTML(src) {
		return finalizePlainText(state.SanitizeMultilineText(src), truncated)
	}

	var out strings.Builder
	out.Grow(min(len(src), htmlMaxOutputBytes))

	var (
		skipTag   string
		skipDepth int
		inPre     bool
		inCode    bool
		listKinds []byte // 'u' or 'o'
		olCounts  []int
		quoteDep  int
	)

	appendRaw := func(seg string) {
		if skipDepth > 0 || seg == "" {
			return
		}
		decoded := html.UnescapeString(seg)
		if !inPre {
			decoded = collapseInlineSpaces(decoded)
		}
		out.WriteString(decoded)
	}

	for i := 0; i < len(src); {
		if out.Len() > htmlMaxOutputBytes*2 {
			truncated = true
			break
		}
		if src[i] != '<' {
			next := strings.IndexByte(src[i:], '<')
			if next < 0 {
				appendRaw(src[i:])
				break
			}
			appendRaw(src[i : i+next])
			i += next
			continue
		}

		// HTML comment <!-- ... -->
		if strings.HasPrefix(src[i:], "<!--") {
			end := strings.Index(src[i+4:], "-->")
			if end < 0 {
				break // unclosed comment -> jump straight to EOF (strictly O(n))
			}
			i += 4 + end + 3
			continue
		}

		// A comparison or a run of literal '<' characters is not a tag.
		// Reject it before scanning for a closing bracket in the next tag.
		if i+1 == len(src) || strings.ContainsRune("<=> \t\n\r", rune(src[i+1])) {
			appendRaw("<")
			i++
			continue
		}

		// Bounded tag scan (never scans past htmlMaxTagBytes -> O(n) worst case)
		limit := min(len(src), i+htmlMaxTagBytes)
		end := findTagEnd(src, i+1, limit)
		if end < 0 {
			// Unclosed '<': emit literal '<' and advance by 1
			appendRaw("<")
			i++
			continue
		}

		tagInner := strings.TrimSpace(src[i+1 : end])
		i = end + 1
		if tagInner == "" || tagInner[0] == '!' || tagInner[0] == '?' {
			continue
		}
		closing := false
		if tagInner[0] == '/' {
			closing = true
			tagInner = strings.TrimSpace(tagInner[1:])
		}
		selfClosing := false
		if !closing && strings.HasSuffix(tagInner, "/") {
			selfClosing = true
			tagInner = strings.TrimSpace(strings.TrimSuffix(tagInner, "/"))
		}
		nameEnd := 0
		for nameEnd < len(tagInner) && ((tagInner[nameEnd] >= 'a' && tagInner[nameEnd] <= 'z') ||
			(tagInner[nameEnd] >= 'A' && tagInner[nameEnd] <= 'Z') ||
			(tagInner[nameEnd] >= '0' && tagInner[nameEnd] <= '9')) {
			nameEnd++
		}
		tagName := strings.ToLower(tagInner[:nameEnd])
		if tagName == "" {
			continue
		}

		// Handle dropped subtrees with nesting support & self-closing guard.
		if skipDepth > 0 {
			if tagName == skipTag {
				if closing {
					skipDepth--
					if skipDepth == 0 {
						skipTag = ""
					}
				} else if !selfClosing {
					skipDepth++
				}
			}
			continue
		}
		if !closing && htmlDropSubtreeTags[tagName] {
			if !selfClosing {
				skipTag = tagName
				skipDepth = 1
			}
			continue
		}

		switch tagName {
		case "h1", "h2":
			if !closing {
				out.WriteString("\n\n## ")
			} else {
				out.WriteString("\n\n")
			}
		case "h3", "h4", "h5", "h6":
			if !closing {
				out.WriteString("\n\n### ")
			} else {
				out.WriteString("\n\n")
			}
		case "p":
			out.WriteString("\n\n")
		case "div", "section", "article", "tr", "summary":
			out.WriteByte('\n')
		case "td", "th":
			if !closing {
				out.WriteString("  ")
			}
		case "br":
			out.WriteByte('\n')
		case "hr":
			out.WriteString("\n---\n")
		case "ul":
			if !closing {
				if len(listKinds) < 4 {
					listKinds = append(listKinds, 'u')
					olCounts = append(olCounts, 0)
				}
				out.WriteByte('\n')
			} else if len(listKinds) > 0 {
				listKinds = listKinds[:len(listKinds)-1]
				olCounts = olCounts[:len(olCounts)-1]
				out.WriteByte('\n')
			}
		case "ol":
			if !closing {
				if len(listKinds) < 4 {
					listKinds = append(listKinds, 'o')
					olCounts = append(olCounts, 0)
				}
				out.WriteByte('\n')
			} else if len(listKinds) > 0 {
				listKinds = listKinds[:len(listKinds)-1]
				olCounts = olCounts[:len(olCounts)-1]
				out.WriteByte('\n')
			}
		case "li":
			if !closing {
				indent := strings.Repeat("  ", max(0, len(listKinds)-1))
				if len(listKinds) > 0 && listKinds[len(listKinds)-1] == 'o' {
					olCounts[len(olCounts)-1]++
					out.WriteString(fmt.Sprintf("\n%s%d. ", indent, olCounts[len(olCounts)-1]))
				} else {
					out.WriteString("\n" + indent + "- ")
				}
			}
		case "blockquote":
			if !closing && quoteDep < 2 {
				quoteDep++
				out.WriteString("\n> ")
			} else if closing && quoteDep > 0 {
				quoteDep--
				out.WriteByte('\n')
			}
		case "pre":
			if !closing {
				inPre = true
				out.WriteString("\n```\n")
			} else {
				inPre = false
				out.WriteString("\n```\n")
			}
		case "code":
			if !inPre {
				if !closing {
					inCode = true
					out.WriteByte('`')
				} else if inCode {
					inCode = false
					out.WriteByte('`')
				}
			}
		}
	}

	// Security invariant: strip ANSI/C0/C1/Bidi AFTER assembling & entity-decoding!
	sanitized := state.SanitizeMultilineText(out.String())
	return finalizePlainText(sanitized, truncated)
}

func findTagEnd(s string, start, limit int) int {
	var quote byte
	for i := start; i < limit; i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '<' {
			return -1
		}
		if c == '>' {
			return i
		}
	}
	return -1
}

func collapseInlineSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	return b.String()
}

func finalizePlainText(s string, alreadyTruncated bool) (string, bool) {
	truncated := alreadyTruncated
	rawLines := strings.Split(s, "\n")
	var clean []string
	blankRun := 0
	for _, line := range rawLines {
		trimmed := strings.TrimRight(line, " ")
		if strings.TrimSpace(trimmed) == "" {
			if len(clean) == 0 || blankRun >= 1 {
				continue
			}
			blankRun++
			clean = append(clean, "")
			continue
		}
		if len(clean) >= htmlMaxLines {
			truncated = true
			break
		}
		blankRun = 0
		clean = append(clean, trimmed)
	}
	for len(clean) > 0 && clean[len(clean)-1] == "" {
		clean = clean[:len(clean)-1]
	}
	joined := strings.Join(clean, "\n")
	if len(joined) > htmlMaxOutputBytes {
		joined = truncateUTF8(joined, htmlMaxOutputBytes)
		truncated = true
	}
	return joined, truncated
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
