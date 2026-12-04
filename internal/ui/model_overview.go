package ui

import (
	"slices"
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// The Overview page is made of tiles the user chooses, orders and sizes.
// What it holds is kept in the settings, as a line: "attention:l,usage:m".
const (
	TileAttention = "attention" // what failed
	TileUsage     = "usage"     // CPU and memory, by source
	TileSources   = "sources"   // how many run, by source
	TileTop       = "top"       // what uses the most CPU
	TilePorts     = "ports"     // what is published on this computer
	TileResources = "resources" // images, volumes, networks, snapshots
	TileEngine    = "engine"    // rungvx and the host
	TileQuick     = "quick"     // the presets
)

// A tile is a third, a half or all of the page wide.
const (
	TileThird = 's'
	TileHalf  = 'm'
	TileFull  = 'l'
)

// tileSizes are the widths a tile can have, narrowest first.
var tileSizes = []rune{TileThird, TileHalf, TileFull}

// Tile is one tile of the Overview page and how wide it is.
type Tile struct {
	ID   string
	Size rune
}

// overviewTiles are all the tiles there are, in the order the page offers
// them, each with the width it has until the user gives it another.
var overviewTiles = []Tile{
	{TileAttention, TileFull},
	{TileUsage, TileHalf},
	{TileSources, TileHalf},
	{TileTop, TileThird},
	{TilePorts, TileThird},
	{TileResources, TileThird},
	{TileEngine, TileHalf},
	{TileQuick, TileFull},
}

// defaultOverview is the page before the user changes it: what runs and
// what it uses. The engine's tile, which the status bar and Settings tell
// too, and the presets', which New sandbox offers, are there to turn on.
func defaultOverview() []Tile {
	var out []Tile
	for _, t := range overviewTiles {
		if t.ID != TileEngine && t.ID != TileQuick {
			out = append(out, t)
		}
	}
	return out
}

// tileSpan is how many sixths of the page a tile of a size takes.
func tileSpan(size rune) int {
	switch size {
	case TileThird:
		return 2
	case TileHalf:
		return 3
	}
	return 6
}

// overviewNone is what the settings keep for a page with no tile on it,
// which an empty line would not tell from one never changed.
const overviewNone = "none"

// parseOverview reads the settings' line. Tiles it does not know, and one
// named twice, are left out; an empty line is the default page.
func parseOverview(line string) []Tile {
	line = strings.TrimSpace(line)
	switch line {
	case "":
		return defaultOverview()
	case overviewNone:
		return nil
	}
	var out []Tile
	for _, part := range strings.Split(line, ",") {
		id, size, _ := strings.Cut(strings.TrimSpace(part), ":")
		at := slices.IndexFunc(overviewTiles, func(t Tile) bool { return t.ID == id })
		if at < 0 || slices.ContainsFunc(out, func(t Tile) bool { return t.ID == id }) {
			continue
		}
		t := overviewTiles[at]
		if r := []rune(size); len(r) == 1 && slices.Contains(tileSizes, r[0]) {
			t.Size = r[0]
		}
		out = append(out, t)
	}
	return out
}

// formatOverview is the line parseOverview reads tiles back from: empty
// for the default page, which then follows what later versions make of it.
func formatOverview(tiles []Tile) string {
	if slices.Equal(tiles, defaultOverview()) {
		return ""
	}
	if len(tiles) == 0 {
		return overviewNone
	}
	parts := make([]string, len(tiles))
	for i, t := range tiles {
		parts[i] = t.ID + ":" + string(t.Size)
	}
	return strings.Join(parts, ",")
}

// EditOverview starts changing the Overview page's tiles. What it held is
// kept until Done, for Cancel to put back.
func (m *Model) EditOverview() {
	if ggui.Peek(m.OverviewEdit) {
		return
	}
	m.overviewBefore = slices.Clone(ggui.Peek(m.Overview))
	m.overviewAt = map[string]int{}
	m.OverviewEdit.Set(true)
}

// DoneOverview keeps the page as it was changed.
func (m *Model) DoneOverview() {
	if !ggui.Peek(m.OverviewEdit) {
		return
	}
	m.OverviewEdit.Set(false)
	line := formatOverview(ggui.Peek(m.Overview))
	if ggui.Peek(m.Settings).Overview != line {
		m.UpdateSettings(func(s *store.Settings) { s.Overview = line })
	}
}

// CancelOverview puts the page back as it was when EditOverview began.
func (m *Model) CancelOverview() {
	if !ggui.Peek(m.OverviewEdit) {
		return
	}
	m.Overview.Set(m.overviewBefore)
	m.OverviewEdit.Set(false)
}

// ResetOverview makes the page the default one. It stays being edited, so
// Cancel still undoes it.
func (m *Model) ResetOverview() { m.Overview.Set(defaultOverview()) }

// ToggleTile takes a tile off the page, or puts it back where it was taken
// from while this edit lasts, and at the end otherwise.
func (m *Model) ToggleTile(id string) {
	tiles := slices.Clone(ggui.Peek(m.Overview))
	if at := slices.IndexFunc(tiles, func(t Tile) bool { return t.ID == id }); at >= 0 {
		if m.overviewAt != nil {
			m.overviewAt[id] = at
		}
		m.Overview.Set(slices.Delete(tiles, at, at+1))
		return
	}
	at := slices.IndexFunc(overviewTiles, func(t Tile) bool { return t.ID == id })
	if at < 0 {
		return
	}
	t := overviewTiles[at]
	if before := slices.IndexFunc(m.overviewBefore, func(t Tile) bool { return t.ID == id }); before >= 0 {
		t.Size = m.overviewBefore[before].Size
	}
	to, ok := m.overviewAt[id]
	if !ok || to > len(tiles) {
		to = len(tiles)
	}
	m.Overview.Set(slices.Insert(tiles, to, t))
}

// MoveTile puts a tile at index to of the page, counted as the page is
// without it: 0 is first.
func (m *Model) MoveTile(id string, to int) {
	tiles := slices.Clone(ggui.Peek(m.Overview))
	from := slices.IndexFunc(tiles, func(t Tile) bool { return t.ID == id })
	if from < 0 {
		return
	}
	t := tiles[from]
	tiles = slices.Delete(tiles, from, from+1)
	tiles = slices.Insert(tiles, max(0, min(to, len(tiles))), t)
	m.Overview.Set(tiles)
}

// DropTile puts tile id beside tile at: before it, or after.
func (m *Model) DropTile(id, at string, before bool) {
	if id == at {
		return
	}
	var rest []Tile
	for _, t := range ggui.Peek(m.Overview) {
		if t.ID != id {
			rest = append(rest, t)
		}
	}
	to := slices.IndexFunc(rest, func(t Tile) bool { return t.ID == at })
	if to < 0 {
		return
	}
	if !before {
		to++
	}
	m.MoveTile(id, to)
}

// SizeTile makes a tile a third, a half or all of the page wide.
func (m *Model) SizeTile(id string, size rune) {
	if !slices.Contains(tileSizes, size) {
		return
	}
	tiles := slices.Clone(ggui.Peek(m.Overview))
	at := slices.IndexFunc(tiles, func(t Tile) bool { return t.ID == id })
	if at < 0 || tiles[at].Size == size {
		return
	}
	tiles[at].Size = size
	m.Overview.Set(tiles)
}
