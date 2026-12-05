package ui

import (
	"image/color"
	"regexp"
	"strings"

	"github.com/ironpark/ggui"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"
)

// What a stretch of a YAML text is, as far as its color goes. A plain
// scalar, a value written as it is, has the text's own color and no token.
type yamlKind uint8

const (
	yamlPlain   yamlKind = iota
	yamlComment          // # to the line's end
	yamlKey              // what is before a mapping's colon
	yamlString           // a quoted scalar, or the lines of a block scalar
	yamlNumber           // 3, 0.5, 1e3, 0x1f
	yamlKeyword          // true, false, null, ~
	yamlPunct            // - : | > [ ] { } ,
	yamlAnchor           // &anchor, *alias, !tag
	yamlMarker           // --- and ...
)

// yamlToken is a stretch of a YAML text, in bytes, and what it is.
type yamlToken struct {
	start, end int
	kind       yamlKind
}

// The colors of YAML: each theme has its own steps of them, picked for its
// surface; a theme that is not the app's has the ones after Or.
var (
	synVars = [...]uitheme.Color{
		yamlComment: uitheme.Var("syn-comment"),
		yamlKey:     uitheme.Var("syn-key"),
		yamlString:  uitheme.Var("syn-string"),
		yamlNumber:  uitheme.Var("syn-number"),
		yamlKeyword: uitheme.Var("syn-keyword"),
		yamlPunct:   uitheme.Var("syn-punct"),
		yamlAnchor:  uitheme.Var("syn-anchor"),
		yamlMarker:  uitheme.Var("syn-marker"),
	}
	synDark = [...]uint32{
		yamlComment: 0x6f6f7b, yamlKey: 0x7cb7ff, yamlString: 0x8fd4a0, yamlNumber: 0xe8a765,
		yamlKeyword: 0xc5a3f7, yamlPunct: 0x8e8e98, yamlAnchor: 0x5cc8c8, yamlMarker: 0xe48fb5,
	}
	synLight = [...]uint32{
		yamlComment: 0x8b8b94, yamlKey: 0x1d5fd1, yamlString: 0x1a7f37, yamlNumber: 0xb45309,
		yamlKeyword: 0x7c3aed, yamlPunct: 0x7c7c85, yamlAnchor: 0x0e7490, yamlMarker: 0xbe185d,
	}
	synColors = func() (out [len(synVars)]color.Color) {
		for k := range synVars {
			if k != int(yamlPlain) {
				out[k] = synVars[k].Or(rgb(synDark[k]))
			}
		}
		return out
	}()
)

// yamlNumberRE is a number as YAML reads one.
var yamlNumberRE = regexp.MustCompile(`^(?:[-+]?(?:\d[\d_]*)?(?:\.\d+)?(?:[eE][-+]?\d+)?|0x[0-9a-fA-F]+|0o[0-7]+|[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)

// yamlScalarKind is what a plain scalar is: a number, a keyword, or text.
func yamlScalarKind(s string) yamlKind {
	switch s {
	case "true", "false", "null", "True", "False", "Null", "TRUE", "FALSE", "NULL", "~":
		return yamlKeyword
	case "", "-", "+", ".":
		return yamlPlain
	}
	if c := s[0]; (c >= '0' && c <= '9' || c == '-' || c == '+' || c == '.') && yamlNumberRE.MatchString(s) {
		return yamlNumber
	}
	return yamlPlain
}

// yamlTokens reads a YAML text into its tokens, in order. It reads a line
// at a time and knows only what colors need: a scalar that runs over
// several lines is read a line at a time too, but for a block scalar,
// whose lines are text whatever they look like.
func yamlTokens(text string) []yamlToken {
	var out []yamlToken
	add := func(a, b int, k yamlKind) {
		if b > a && k != yamlPlain {
			out = append(out, yamlToken{a, b, k})
		}
	}
	block := -1 // in a block scalar: the column its lines are indented past
	for pos := 0; pos <= len(text); {
		end := strings.IndexByte(text[pos:], '\n')
		if end < 0 {
			end = len(text)
		} else {
			end += pos
		}
		yamlLineTokens(strings.TrimRight(text[pos:end], "\r"), pos, &block, add)
		pos = end + 1
	}
	return out
}

// yamlLead is where a line's own content starts: past its indent and the
// dashes of the sequences it is an item of. dash is the column of the last
// of those dashes, -1 with none; marker says the line starts a document.
func yamlLead(l string) (col, dash int, marker bool) {
	dash = -1
	for col < len(l) && l[col] == ' ' {
		col++
	}
	if col == 0 && (strings.HasPrefix(l, "---") || strings.HasPrefix(l, "...")) && (len(l) == 3 || l[3] == ' ') {
		marker = true
		col = 3
		for col < len(l) && l[col] == ' ' {
			col++
		}
	}
	for col < len(l) && l[col] == '-' && (col+1 == len(l) || l[col+1] == ' ') {
		dash = col
		col++
		for col < len(l) && l[col] == ' ' {
			col++
		}
	}
	return col, dash, marker
}

// yamlQuoteEnd is where the quoted scalar that starts at i ends, past its
// closing quote, or the line's end when it is not closed on the line.
func yamlQuoteEnd(l string, i int) int {
	q := l[i]
	for j := i + 1; j < len(l); j++ {
		switch {
		case q == '"' && l[j] == '\\':
			j++
		case l[j] == q:
			if q == '\'' && j+1 < len(l) && l[j+1] == '\'' {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(l)
}

// yamlKeyEnd is where the colon is of the key that starts at i, or -1 when
// what starts there is no key: a colon ends a key only before a space or
// the line's end, so the one of a URL does not.
func yamlKeyEnd(l string, i int) int {
	if i >= len(l) {
		return -1
	}
	switch l[i] {
	case '#', '[', '{', '|', '>', '&', '*', '!':
		return -1
	case '"', '\'':
		j := yamlQuoteEnd(l, i)
		for j < len(l) && l[j] == ' ' {
			j++
		}
		if j < len(l) && l[j] == ':' && (j+1 == len(l) || l[j+1] == ' ') {
			return j
		}
		return -1
	}
	for j := i; j < len(l); j++ {
		switch {
		case l[j] == ':' && (j+1 == len(l) || l[j+1] == ' '):
			return j
		case l[j] == '#' && l[j-1] == ' ':
			return -1
		}
	}
	return -1
}

// yamlBlockHead reports whether s, which starts with | or >, starts a
// block scalar: nothing but its indicators before the line's end or a
// comment. n is how long the indicators are.
func yamlBlockHead(s string) (n int, ok bool) {
	n = 1
	for n < len(s) && strings.IndexByte("+-0123456789", s[n]) >= 0 {
		n++
	}
	rest := strings.TrimLeft(s[n:], " ")
	return n, rest == "" || rest[0] == '#' && len(rest) < len(s[n:])
}

// yamlLineTokens reads one line, which starts at base in the text.
func yamlLineTokens(l string, base int, block *int, add func(a, b int, k yamlKind)) {
	blank := strings.TrimSpace(l) == ""
	col, dash, marker := yamlLead(l)
	if *block >= 0 {
		indent := len(l) - len(strings.TrimLeft(l, " "))
		if blank {
			return
		}
		if indent > *block && !marker {
			add(base+indent, base+len(l), yamlString)
			return
		}
		*block = -1
	}
	if blank {
		return
	}
	if marker {
		add(base, base+3, yamlMarker)
	}
	for i := 0; i < col; i++ {
		if l[i] == '-' && !(marker && i < 3) {
			add(base+i, base+i+1, yamlPunct)
		}
	}
	// What a block scalar's lines are indented past: the key it is the
	// value of, or with none the sequence it is an item of.
	past := col
	i := col
	if k := yamlKeyEnd(l, i); k >= 0 {
		ke := k
		for ke > i && l[ke-1] == ' ' {
			ke--
		}
		add(base+i, base+ke, yamlKey)
		add(base+k, base+k+1, yamlPunct)
		i = k + 1
	} else if dash >= 0 {
		past = dash
	}

	flow := 0
	for i < len(l) {
		c := l[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c == '#' && (i == 0 || l[i-1] == ' ' || l[i-1] == '\t'):
			add(base+i, base+len(l), yamlComment)
			return
		case c == '"' || c == '\'':
			j := yamlQuoteEnd(l, i)
			// In a flow mapping a quoted scalar before a colon is a key.
			k := j
			for k < len(l) && l[k] == ' ' {
				k++
			}
			if flow > 0 && k < len(l) && l[k] == ':' {
				add(base+i, base+j, yamlKey)
			} else {
				add(base+i, base+j, yamlString)
			}
			i = j
		case c == '[' || c == '{':
			flow++
			add(base+i, base+i+1, yamlPunct)
			i++
		case c == ']' || c == '}':
			flow = max(flow-1, 0)
			add(base+i, base+i+1, yamlPunct)
			i++
		case flow > 0 && (c == ',' || c == ':'):
			add(base+i, base+i+1, yamlPunct)
			i++
		case c == '&' || c == '*' || c == '!':
			j := i + 1
			for j < len(l) && l[j] != ' ' && !(flow > 0 && strings.IndexByte(",]}", l[j]) >= 0) {
				j++
			}
			add(base+i, base+j, yamlAnchor)
			i = j
		case (c == '|' || c == '>') && flow == 0:
			if n, ok := yamlBlockHead(l[i:]); ok {
				add(base+i, base+i+n, yamlPunct)
				*block = past
				i += n
				continue
			}
			fallthrough
		default:
			// A plain scalar: to a comment or the line's end, or in a flow
			// to what ends it there. Before a colon in a flow it is a key.
			j, key := i, false
			for ; j < len(l); j++ {
				if l[j] == '#' && l[j-1] == ' ' {
					break
				}
				if flow > 0 {
					if strings.IndexByte(",]}", l[j]) >= 0 {
						break
					}
					if l[j] == ':' && (j+1 == len(l) || strings.IndexByte(" ,]}", l[j+1]) >= 0) {
						key = true
						break
					}
				}
			}
			e := j
			for e > i && l[e-1] == ' ' {
				e--
			}
			if key {
				add(base+i, base+e, yamlKey)
			} else {
				add(base+i, base+e, yamlScalarKind(l[i:e]))
			}
			i = max(j, i+1)
		}
	}
}

// yamlColors colors a YAML text for an editor that shows it: it is asked
// at every frame, so it reads the text only when the text has changed.
func yamlColors() func(text string) []widget.TextColor {
	var (
		last string
		done bool
		out  []widget.TextColor
	)
	return func(text string) []widget.TextColor {
		if done && text == last {
			return out
		}
		toks := yamlTokens(text)
		out = make([]widget.TextColor, len(toks))
		for i, t := range toks {
			out[i] = widget.TextColor{Start: t.start, End: t.end, Color: synColors[t.kind]}
		}
		last, done = text, true
		return out
	}
}

// yamlShown is a line of a YAML text and its tokens, which count from the
// line's start.
type yamlShown struct {
	text string
	toks []yamlToken
}

// yamlLines breaks a YAML text into its lines, each with its tokens.
func yamlLines(text string) []yamlShown {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	toks := yamlTokens(text)
	var out []yamlShown
	ti := 0
	for pos := 0; pos <= len(text); {
		end := strings.IndexByte(text[pos:], '\n')
		if end < 0 {
			end = len(text)
		} else {
			end += pos
		}
		line := yamlShown{text: text[pos:end]}
		for ti < len(toks) && toks[ti].start < end {
			t := toks[ti]
			line.toks = append(line.toks, yamlToken{t.start - pos, min(t.end, end) - pos, t.kind})
			ti++
		}
		out = append(out, line)
		pos = end + 1
	}
	return out
}

// spans are the line's stretches, each in its color.
func (l yamlShown) spans() []widget.TextSpan {
	if len(l.toks) == 0 {
		return []widget.TextSpan{widget.Span(l.text)}
	}
	out := make([]widget.TextSpan, 0, 2*len(l.toks)+1)
	at := 0
	for _, t := range l.toks {
		if t.start > at {
			out = append(out, widget.Span(l.text[at:t.start]))
		}
		out = append(out, widget.Span(l.text[t.start:t.end]).Color(synColors[t.kind]))
		at = t.end
	}
	if at < len(l.text) {
		out = append(out, widget.Span(l.text[at:]))
	}
	return out
}

// yamlText shows a YAML text in its colors: its lines, of which only those
// in view are made, and across which a selection runs and is copied.
func yamlText(text string) ggui.Widget {
	lines := ggui.State(yamlLines(text)).WithEqual(nil)
	return widget.Lines(lines, yamlShown.spans).
		StyleKey(uitheme.MonoKey, uitheme.Default().Mono).Style(ggui.TextStyle{Size: 12}).Wrap(true)
}
