package ui

import (
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	uitheme "github.com/ironpark/ggui/ui/theme"
	"github.com/ironpark/ggui/widget"
)

// The editor's measures: how many ways to complete what is typed are
// shown, how high a line of it is, and what its frame adds to its lines.
const (
	yamlChoicesShown = 6
	yamlLineHeight   = 18.0
	yamlFieldPad     = 20.0
)

// yamlSuggest is what is offered for the word at the caret: the ways to
// complete it, the first the one Tab writes, and the word they are for.
type yamlSuggest struct {
	choices []yamlChoice
	from    int
	prefix  string
}

// yamlEditor is a field to write YAML in: in its colors, in the code's
// font, and with a new line indented as the one before it asks.
//
// With choose it completes what is typed, a key or the value of one: the
// ways to are shown in a line under the field, and Tab writes the first.
// They are under the field and not at the caret, where ggui's editor does
// not say it is. can, when it is not nil, says whether choose has anything
// to complete with: the line says so only then.
func yamlEditor(value ggui.Binding[string], lines int, placeholder, name string, choose func(yamlCursor) []yamlChoice, can ggui.Readable[bool]) ggui.Widget {
	offered := ggui.State(yamlSuggest{}).WithEqual(func(a, b yamlSuggest) bool {
		return len(a.choices) == 0 && len(b.choices) == 0
	})
	f := ui.TextField(value).Multiline().Lines(lines).Placeholder(placeholder).Name(name).
		Style(ggui.TextStyle{Font: uitheme.Default().Mono.Font, Size: 12, LineHeight: yamlLineHeight / 12}).
		Colors(yamlColors())
	in := f.Input()
	has := func() bool { return len(ggui.Peek(offered).choices) > 0 }
	none := func() {
		if has() {
			offered.Set(yamlSuggest{})
		}
	}
	// What is offered follows what is typed: the caret is where the last
	// edit left it.
	offer := func() {
		st := in.EditingState()
		if choose == nil || st.Composing || st.Anchor != st.Caret {
			none()
			return
		}
		cur, ok := yamlCursorAt(st.Text, st.Caret)
		if !ok {
			none()
			return
		}
		list := choose(cur)
		if len(list) > yamlChoicesShown {
			list = list[:yamlChoicesShown]
		}
		offered.Set(yamlSuggest{choices: list, from: cur.from, prefix: cur.prefix})
	}
	take := func() {
		s := ggui.Peek(offered)
		st := in.EditingState()
		// The caret may have gone elsewhere by a click since.
		if len(s.choices) == 0 || st.Caret < s.from || st.Text[s.from:st.Caret] != s.prefix {
			none()
			return
		}
		in.Select(s.from, st.Caret)
		in.Replace(s.choices[0].insert)
	}
	plain := func(ev ggui.KeyEvent) bool { return ev.Kind == ggui.KeyPress && ev.Mods == (ggui.Mods{}) }
	f.OnChange(func(string) { offer() })
	// Tab and Escape are the field's only while something is offered:
	// otherwise Tab leaves the field and Escape closes what the field is in.
	f.ClaimKeys(func(ev ggui.KeyEvent) bool {
		return plain(ev) && has() && (ev.Key == ggui.KeyTab || ev.Key == ggui.KeyEscape)
	})
	f.OnKey(func(ev ggui.KeyEvent) bool {
		if ev.Kind != ggui.KeyPress {
			return false
		}
		switch ev.Key {
		case ggui.KeyTab:
			if plain(ev) && has() {
				take()
				return true
			}
		case ggui.KeyEscape:
			if has() {
				none()
				return true
			}
		case ggui.KeyEnter, ggui.KeyNumpadEnter:
			if plain(ev) {
				st := in.EditingState()
				in.Replace("\n" + yamlIndentAfter(st.Text[:min(st.Anchor, st.Caret)]))
				return true
			}
		case ggui.KeyArrowUp, ggui.KeyArrowDown, ggui.KeyArrowLeft, ggui.KeyArrowRight,
			ggui.KeyHome, ggui.KeyEnd, ggui.KeyPageUp, ggui.KeyPageDown:
			// The caret leaves the word.
			none()
		}
		return false
	})
	// The field is as tall as its lines whatever is in it: a long text
	// scrolls in it, and does not push what is under the field away.
	var field ggui.Widget = widget.Box(f).Height(float64(lines)*yamlLineHeight + yamlFieldPad)
	if choose == nil {
		return field
	}
	key := func(label string) ggui.Widget {
		return widget.Box(widget.Text(label).Size(11).Color(colorGray).NoWrap()).Pad(1, 5).Radius(4).Fill(uitheme.Secondary)
	}
	word := func(c yamlChoice, first bool) ggui.Widget {
		t := ui.Mono(c.label).Size(12).NoWrap()
		if !first {
			return t.Color(colorGray)
		}
		return t.Weight(ggui.WeightSemibold)
	}
	if can == nil {
		can = ggui.State(true)
	}
	type shown struct {
		yamlSuggest
		can bool
	}
	line := ggui.View(ggui.Combine(offered, can, func(s yamlSuggest, can bool) shown { return shown{s, can} }).WithEqual(nil), func(s shown) ggui.Widget {
		if len(s.choices) == 0 {
			if !s.can {
				return ggui.Empty()
			}
			return widget.Row(key("Tab"), widget.Text(tr("completes a key or a value as you type")).Size(12).Color(colorDim).NoWrap()).
				Gap(6).Align(widget.AlignCenter)
		}
		cells := []ggui.Widget{key("Tab")}
		for i, c := range s.choices {
			cells = append(cells, word(c, i == 0))
		}
		return widget.Row(cells...).Gap(10).Align(widget.AlignCenter)
	})
	return widget.Column(field, widget.Box(line).Height(20).Clip()).Gap(6).Stretch()
}
