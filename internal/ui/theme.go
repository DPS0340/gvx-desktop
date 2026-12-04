package ui

import (
	"image/color"

	"github.com/ironpark/ggui"
	uitheme "github.com/ironpark/ggui/ui/theme"
)

// panelColorKey is the theme's color of the panel a page is set into.
var panelColorKey = uitheme.CSSColor("panel")

// The window is one surface, the chrome, that the header and the sidebar
// share, with the page a panel set into it a shade apart. A theme that is
// not the app's, as the one a test lays a tree out under, has no panel
// color: the page's background stands in.
var (
	colorChrome color.Color = uitheme.Sidebar
	colorPanel  color.Color = uitheme.Var("panel").Or(uitheme.Bg)
)

// The app's own colors beside the theme's: text a step quieter than the
// muted one, for labels and column heads; the surface of what rises over a
// page, as the details sheet; and the fill of the row or the item that is
// chosen.
var (
	dimColorKey    = uitheme.CSSColor("dim")
	sheetColorKey  = uitheme.CSSColor("sheet")
	strongColorKey = uitheme.CSSColor("strong")

	colorDim   color.Color = uitheme.Var("dim").Or(uitheme.MutedFg)
	colorSheet color.Color = uitheme.Var("sheet").Or(uitheme.Popover)
	// colorStrong is a line meant to be seen: a dashed frame, a grip.
	colorStrong color.Color = uitheme.Var("strong").Or(uitheme.InputBorder)
	// colorLine is the line around a control, a step stronger than the
	// hairline between rows.
	colorLine color.Color = uitheme.InputBorder
)

// The colors of what a chart tells apart, in the order they are given
// out: blue, orange, aqua, yellow, magenta. Each theme has its own steps of
// them, picked for its surface.
var (
	seriesKeys  = [...]ggui.EnvKey[color.Color]{uitheme.CSSColor("series-1"), uitheme.CSSColor("series-2"), uitheme.CSSColor("series-3"), uitheme.CSSColor("series-4"), uitheme.CSSColor("series-5")}
	seriesDark  = [...]uint32{0x338ced, 0xe76624, 0x00a888, 0xd28e05, 0xe24d8b}
	seriesLight = [...]uint32{0x257de0, 0xf47230, 0x00b894, 0xf2a600, 0xee7fac}

	colorSeries = [...]color.Color{
		uitheme.Var("series-1").Or(colorBlue), uitheme.Var("series-2").Or(colorAmber), uitheme.Var("series-3").Or(colorGreen),
		uitheme.Var("series-4").Or(colorAmber), uitheme.Var("series-5").Or(colorRed),
	}
)

// Themes are the app's dark and light themes: Zinc with a blue accent, set
// compact, 13px text on hairlines, with the chrome's and the panel's
// colors. Cards are the panel's color: what groups a page is its lines and
// its space, not raised surfaces.
func Themes() (dark, light *uitheme.Theme) {
	preset := uitheme.Preset{Base: uitheme.BaseZinc, Accent: uitheme.AccentBlue}
	compact := func(t *uitheme.Theme) {
		t.Text.Size, t.Text.LineHeight = 13, 18.0/13
		t.Heading.Size, t.Heading.LineHeight = 14, 20.0/14
		t.ButtonPad, t.FieldPad = ggui.Insets(5, 12), ggui.Insets(5, 10)
		t.Radius = 7
		t.Primary, t.PrimaryFg = rgb(0x2563eb), rgb(0xffffff)
		t.PrimaryHover = rgb(0x1d4ed8)
		t.SidebarPrimary = rgb(0x3b82f6)
	}
	dark = preset.Dark().Clone()
	compact(dark)
	dark.Sidebar = rgb(0x09090b)
	dark.Bg, dark.Card, dark.Popover = rgb(0x0e0e11), rgb(0x0e0e11), rgb(0x121214)
	dark.Border, dark.SidebarBorder, dark.InputBorder = rgb(0x1f1f23), rgb(0x1f1f23), rgb(0x2a2a2f)
	dark.Muted, dark.Accent, dark.SidebarAccent = rgb(0x18181b), rgb(0x18181b), rgb(0x18181b)
	dark.Secondary = rgb(0x1f1f23)
	dark.MutedFg = rgb(0xa1a1aa)
	dark = dark.Set(panelColorKey, color.Color(rgb(0x0e0e11))).
		Set(dimColorKey, color.Color(rgb(0x8e8e98))).
		Set(sheetColorKey, color.Color(rgb(0x121214))).
		Set(strongColorKey, color.Color(rgb(0x3f3f46)))
	light = preset.Light().Clone()
	compact(light)
	light.Sidebar = rgb(0xf4f4f5)
	light.Bg, light.Card, light.Popover = rgb(0xffffff), rgb(0xffffff), rgb(0xffffff)
	light.Border, light.SidebarBorder, light.InputBorder = rgb(0xe9e9ec), rgb(0xe9e9ec), rgb(0xd4d4d8)
	light.Muted, light.Accent, light.SidebarAccent = rgb(0xf4f4f5), rgb(0xf1f1f3), rgb(0xe8e8eb)
	light.MutedFg = rgb(0x63636b)
	light = light.Set(panelColorKey, color.Color(rgb(0xffffff))).
		Set(dimColorKey, color.Color(rgb(0x7c7c85))).
		Set(sheetColorKey, color.Color(rgb(0xffffff))).
		Set(strongColorKey, color.Color(rgb(0xc4c4cc)))
	for i, key := range seriesKeys {
		dark = dark.Set(key, color.Color(rgb(seriesDark[i])))
		light = light.Set(key, color.Color(rgb(seriesLight[i])))
	}
	return dark, light
}

// panelRadius rounds the corners of the page's panel, and panelGap is the
// chrome that shows past its far edges, as wide as the sidebar's own space
// at the window's edge.
const (
	panelRadius = 10
	panelGap    = 8
)

// insetPanelWidget is the page's panel: a rounded surface with a line
// around it, set into the chrome. The header is over it and the sidebar
// beside it; a strip of the chrome runs along its other two edges, so the
// chrome frames it all the way around.
type insetPanelWidget struct {
	child ggui.Widget
}

// insetPanel sets child into the chrome as the page's panel.
func insetPanel(child ggui.Widget) ggui.Widget { return &insetPanelWidget{child: child} }

// Layout implements ggui.Widget.
func (p *insetPanelWidget) Layout(c ggui.Constraints, env ggui.Env) ggui.Size {
	size := ggui.Sz(c.MaxW, c.MaxH)
	p.child.Layout(ggui.Tight(p.inner(size)), env)
	return size
}

// inner is the panel's size in a room of size.
func (p *insetPanelWidget) inner(size ggui.Size) ggui.Size {
	return ggui.Sz(max(0, size.W-panelGap), max(0, size.H-panelGap))
}

// Paint implements ggui.Widget.
func (p *insetPanelWidget) Paint(dst *ggui.Canvas, r ggui.Rect) {
	in := ggui.Rct(r.Origin, p.inner(r.Size))
	dst.FillRoundRect(in, panelRadius, colorPanel)
	// What the page paints to its edges keeps inside the corners.
	dst.ClipRoundRect(in, panelRadius, func(dst *ggui.Canvas) { dst.Paint(p.child, in) })
	dst.StrokeRoundRect(in, panelRadius, 1, colorBorder)
}
