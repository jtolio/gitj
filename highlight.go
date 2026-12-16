package main

import (
	"image/color"
	"path"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
)

// span is a byte range of a line and the color to draw it in.
type span struct {
	start, end int
	col        color.NRGBA
}

// Files larger than this are shown without syntax colors.
const maxHighlightSize = 1 << 20

var (
	syntaxStyle  = styles.Get("github-dark")
	syntaxColors = map[chroma.TokenType]color.NRGBA{}
)

func syntaxColor(t chroma.TokenType) color.NRGBA {
	if c, ok := syntaxColors[t]; ok {
		return c
	}
	c := colFg
	if e := syntaxStyle.Get(t); e.Colour.IsSet() {
		c = color.NRGBA{R: e.Colour.Red(), G: e.Colour.Green(), B: e.Colour.Blue(), A: 0xff}
	}
	syntaxColors[t] = c
	return c
}

// highlight returns the colored spans of each line of a file, chosen by
// the language that the file name indicates. The spans of a line cover it
// completely. It returns nil when the language is unknown.
func highlight(name string, lines []string) [][]span {
	lexer := lexers.Match(path.Base(name))
	size := 0
	for _, l := range lines {
		size += len(l) + 1
	}
	if lexer == nil || size > maxHighlightSize {
		return nil
	}
	next, err := chroma.Coalesce(lexer).Tokenise(nil, strings.Join(lines, "\n"))
	if err != nil {
		return nil
	}
	out := make([][]span, len(lines))
	line, off := 0, 0
	for tok := next(); tok != chroma.EOF; tok = next() {
		col := syntaxColor(tok.Type)
		for v := tok.Value; line < len(lines); {
			part, rest, more := strings.Cut(v, "\n")
			if end := min(off+len(part), len(lines[line])); end > off {
				spans := out[line]
				// Spaces take the color of the text before them, which
				// keeps the number of spans low.
				if n := len(spans); n > 0 && (spans[n-1].col == col || strings.TrimSpace(part) == "") {
					spans[n-1].end = end
				} else {
					out[line] = append(spans, span{off, end, col})
				}
				off = end
			}
			if !more {
				break
			}
			line, off, v = line+1, 0, rest
		}
	}
	// A lexer that drops text would leave gaps. Fall back to plain lines.
	for i, spans := range out {
		if n := len(spans); n == 0 && lines[i] != "" || n > 0 && spans[n-1].end != len(lines[i]) {
			out[i] = []span{{0, len(lines[i]), colFg}}
		}
	}
	return out
}
