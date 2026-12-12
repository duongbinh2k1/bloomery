package knowledge

import (
	"strings"
	"unicode/utf8"
)

// MaxChunkBytes bounds a chunk's body: small enough that a handful fit in
// a prompt, large enough to keep a paragraph whole.
const MaxChunkBytes = 1500

// chunk is a piece of a document: the headings above it and its text.
type chunk struct {
	heading string
	body    string
}

// split cuts Markdown into chunks along its headings (outside fenced code)
// and, within a section, at blank lines, so each chunk is at most
// MaxChunkBytes. The heading path starts with the document title.
func split(title, text string) []chunk {
	var (
		out     []chunk
		path    []string
		section strings.Builder
		fence   string
	)
	flush := func() {
		heading := headingPath(title, path)
		for _, body := range pack(section.String()) {
			out = append(out, chunk{heading: heading, body: body})
		}
		section.Reset()
	}
	for line := range strings.Lines(text) {
		trimmed := strings.TrimSpace(line)
		if f := fenceOf(trimmed); f != "" && (fence == "" || strings.HasPrefix(trimmed, fence)) {
			if fence == "" {
				fence = f
			} else {
				fence = ""
			}
		}
		if level, h := atxHeading(trimmed); fence == "" && level > 0 {
			flush()
			if level-1 < len(path) {
				path = path[:level-1]
			}
			for len(path) < level-1 {
				path = append(path, "")
			}
			path = append(path, h)
			continue
		}
		section.WriteString(line)
	}
	flush()
	return out
}

func fenceOf(line string) string {
	for _, f := range []string{"```", "~~~"} {
		if strings.HasPrefix(line, f) {
			return f
		}
	}
	return ""
}

// atxHeading returns the level and text of a "# Heading" line.
func atxHeading(line string) (int, string) {
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || (level < len(line) && line[level] != ' ') {
		return 0, ""
	}
	return level, strings.TrimSpace(strings.TrimRight(line[level:], "#"))
}

func headingPath(title string, path []string) string {
	parts := make([]string, 0, len(path)+1)
	for _, p := range path {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 || parts[0] != title {
		parts = append([]string{title}, parts...)
	}
	return strings.Join(parts, " › ")
}

// pack groups the paragraphs of a section into bodies of at most
// MaxChunkBytes; a longer paragraph is cut on rune boundaries.
func pack(section string) []string {
	var out []string
	var cur strings.Builder
	emit := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	for _, para := range strings.Split(section, "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		if cur.Len() > 0 && cur.Len()+2+len(para) > MaxChunkBytes {
			emit()
		}
		for len(para) > MaxChunkBytes {
			cut := MaxChunkBytes
			for cut > 0 && !utf8.RuneStart(para[cut]) {
				cut--
			}
			cur.WriteString(para[:cut])
			emit()
			para = para[cut:]
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(para)
	}
	emit()
	return out
}
