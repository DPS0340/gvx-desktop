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
// complete it, the one of them Tab writes, and the word they are for.
type yamlSuggest struct {
	choices []yamlChoice
	at      int
	from    int
	prefix  string
}

// yamlEditor is a field to write YAML in: in its colors, in the code's
// font, and with a new line indented as the one before it asks.
//
// With choose it completes what is typed, a key or the value of one: the
// ways to are listed under the caret, the arrows go through them and Tab
// writes the one they are at. can, when it is not nil, says whether choose
// has anything to complete with: a line under the field says so only then.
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
	move := func(by int) {
		s := ggui.Peek(offered)
		s.at = (s.at + by + len(s.choices)) % len(s.choices)
		offered.Set(s)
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
		in.Replace(s.choices[min(s.at, len(s.choices)-1)].insert)
	}
	plain := func(ev ggui.KeyEvent) bool { return ev.Kind == ggui.KeyPress && ev.Mods == (ggui.Mods{}) }
	f.OnChange(func(string) { offer() })
	// Tab and Escape are the field's only while something is offered:
	// otherwise Tab leaves the field and Escape closes what the field is in.
	f.ClaimKeys(func(ev ggui.KeyEvent) bool {
		return plain(ev) && has() && (ev.Key == ggui.KeyTab || ev.Key == ggui.KeyEscape)
	})
	arrows := func(ev ggui.KeyEvent) bool {
		return plain(ev) && len(ggui.Peek(offered).choices) > 1 && (ev.Key == ggui.KeyArrowUp || ev.Key == ggui.KeyArrowDown)
	}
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
			// Up and down go through what is offered, when there is more
			// than one: any other way, the caret leaves the word.
			if arrows(ev) {
				move(map[bool]int{true: 1, false: -1}[ev.Key == ggui.KeyArrowDown])
				return true
			}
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
	field = &yamlAtCaret{field: field, offered: offered}
	if can == nil {
		can = ggui.State(true)
	}
	hint := ggui.View(can, func(can bool) ggui.Widget {
		if !can {
			return ggui.Empty()
		}
		return widget.Row(yamlKeyCap("Tab"), widget.Text(tr("completes a key or a value as you type")).Size(12).Color(colorDim).NoWrap()).
			Gap(6).Align(widget.AlignCenter)
	})
	return widget.Column(field, widget.Box(hint).Height(20).Clip()).Gap(6).Stretch()
}

func yamlKeyCap(label string) ggui.Widget {
	return widget.Box(widget.Text(label).Size(11).Color(colorGray).NoWrap()).Pad(1, 5).Radius(4).Fill(uitheme.Secondary)
}

// yamlAtCaret is a YAML field with what is offered for the word being
// typed listed at the caret, over whatever is under the field.
type yamlAtCaret struct {
	field   ggui.Widget
	offered *ggui.StateValue[yamlSuggest]
	env     ggui.Env
}

func (w *yamlAtCaret) Layout(c ggui.Constraints, env ggui.Env) ggui.Size {
	w.env = env
	return w.field.Layout(c, env)
}

func (w *yamlAtCaret) Paint(dst *ggui.Canvas, r ggui.Rect) {
	dst.Paint(w.field, r)
	s := w.offered.Get()
	if len(s.choices) == 0 {
		return
	}
	// The caret the field has just painted: none when the field has no
	// focus, or has scrolled the caret out of sight.
	caret, ok := dst.CaretRect()
	if !ok {
		return
	}
	list := yamlChoiceList(s)
	dst.Overlay(func(dst *ggui.Canvas) {
		const gap, edge = 4.0, 8.0
		room := dst.Size()
		size := list.Layout(ggui.Loose(ggui.Sz(420, 240)), w.env)
		at := ggui.Pt(caret.Origin.X-9, caret.Origin.Y+caret.Size.H+gap)
		// Over the caret where there is no room under it, and no further
		// right than the window goes.
		if at.Y+size.H > room.H-edge && caret.Origin.Y-gap-size.H >= edge {
			at.Y = caret.Origin.Y - gap - size.H
		}
		at.X = max(edge, min(at.X, room.W-edge-size.W))
		dst.Paint(list, ggui.Rct(at, size))
	})
}

// yamlChoiceList is the list at the caret: the ways to complete the word,
// with the one Tab writes marked.
func yamlChoiceList(s yamlSuggest) ggui.Widget {
	rows := make([]ggui.Widget, len(s.choices))
	for i, c := range s.choices {
		label := ui.Mono(c.label).Size(12).NoWrap()
		row := widget.Box(widget.Row(widget.Expanded(label.Color(colorGray))).Align(widget.AlignCenter)).Pad(3, 8).Radius(5)
		if i == s.at {
			row = widget.Box(widget.Row(widget.Expanded(label.Weight(ggui.WeightSemibold)), yamlKeyCap("Tab")).
				Gap(12).Align(widget.AlignCenter)).Pad(3, 8).Radius(5).Fill(uitheme.Accent)
		}
		rows[i] = row
	}
	return widget.Box(widget.Column(rows...).Stretch()).Pad(4).Radius(8).
		Fill(uitheme.Popover).Border(1, colorBorder).Shadow(uitheme.Default().PanelShadow)
}
