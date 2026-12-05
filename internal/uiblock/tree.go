// Package uiblock is the blocks drawn from trees of a fixed vocabulary:
// an extension's view render result. A tree comes as JSON and is read here
// strictly, as untrusted: an unknown kind or field (a raw colour, say) is
// refused, as is a tone that is not a token, an icon not in the bundled
// Lucide set, a tree too large or too deep, and text that could pass for
// something else. What survives is the pure-Go Node tree and the messages
// its nodes send.
package uiblock

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The UI vocabulary's kinds (36 kinds).
const (
	KindColumn      = "column"
	KindRow         = "row"
	KindStack       = "stack"
	KindCard        = "card"
	KindScroll      = "scroll"
	KindWrap        = "wrap"
	KindGrid        = "grid"
	KindSplit       = "split"
	KindCollapsible = "collapsible"
	KindBreadcrumb  = "breadcrumb"
	KindTree        = "tree"
	KindTreeItem    = "tree_item"
	KindText        = "text"
	KindIcon        = "icon"
	KindPill        = "pill"
	KindChip        = "chip"
	KindButton      = "button"
	KindList        = "list"
	KindInput       = "input"
	KindTextarea    = "textarea"
	KindToggle      = "toggle"
	KindSelect      = "select"
	KindTabs        = "tabs"
	KindTable       = "table"
	KindMarkdown    = "markdown"
	KindCode        = "code"
	KindProgress    = "progress"
	KindDivider     = "divider"
	KindChart       = "chart"
	KindGraph       = "graph"
	KindMenu        = "menu"
	KindMenuItem    = "menu_item"
	KindCheckbox    = "checkbox"
	KindDialog      = "dialog"
	KindDag         = "dag"
	KindEmpty       = "empty"
)

// Revision counts the additions to the vocabulary an extension can ask a
// host about before it sends them, as HostInfo's ui_revision: an older
// host refuses a tree with a kind it does not know.
//
//	1: the first 35 kinds
//	2: the empty kind, and a row, column, wrap or grid that takes taps
//	   and is checked drawn as the one chosen
//	3: a dialog of size large is wide enough for two columns; an older
//	   host draws it as narrow as any other
const Revision = 3

// Kinds are the vocabulary, in canonical order.
var Kinds = []string{KindColumn, KindRow, KindStack, KindCard, KindScroll, KindWrap, KindGrid, KindSplit,
	KindCollapsible, KindBreadcrumb, KindTree, KindTreeItem, KindText, KindIcon, KindPill, KindChip, KindButton,
	KindList, KindInput, KindTextarea, KindToggle, KindSelect, KindTabs, KindTable, KindMarkdown, KindCode,
	KindProgress, KindDivider, KindChart, KindGraph, KindMenu, KindMenuItem, KindCheckbox, KindDialog, KindDag, KindEmpty}

// Charts are the kinds of chart a chart node draws.
var Charts = []string{"line", "bar", "sparkline", "donut", "pie"}

// Tones are the colour tokens a node may take.
var Tones = []string{"", "muted", "faint", "accent", "success", "warning", "danger"}

// Checks are the tri-state check tokens a checkbox or tree_item may take.
var Checks = []string{"", "on", "off", "mixed"}

// BadgeVariants are the style variant tokens a Badge may take.
var BadgeVariants = []string{"", "soft", "solid", "outline", "mono"}

// variantsOf says which variant tokens each node kind accepts (excluding "").
var variantsOf = map[string][]string{
	KindRow:      {"toolbar"},
	KindButton:   {"primary", "secondary", "outline", "ghost", "danger"},
	KindCard:     {"primary", "secondary", "outline", "ghost", "danger", "soft"},
	KindPill:     {"soft", "solid", "outline"},
	KindChip:     {"soft", "solid", "outline"},
	KindInput:    {"password"},
	KindProgress: {"spinner"},
	KindScroll:   {"follow"},
	KindTreeItem: {"badge"},
	KindMenu:     {"ghost", "outline", "context"},
	KindDialog:   {"danger"},
	KindEmpty:    {"outline"},
}

// Variants are every style variant token, for docs; VariantsOf says which a kind takes.
var Variants = []string{"", "primary", "secondary", "outline", "ghost", "danger", "soft", "solid", "password", "spinner", "follow", "badge", "toolbar", "context"}

// VariantsOf returns the non-empty variant tokens accepted by kind.
func VariantsOf(kind string) []string {
	return slices.Clone(variantsOf[kind])
}

// The bounds of a tree.
const (
	maxTreeJSON   = 512 << 10
	maxNodes      = 2000
	maxDepth      = 24
	maxNodeText   = 8 << 10
	maxLongText   = 32 << 10 // a markdown's or code's
	maxTreeText   = 256 << 10
	maxKey        = 128
	maxDrag       = 256
	maxDragGroup  = 64
	maxDropAccept = 16
	maxScrollH    = 4000
	maxTableCols  = 16
	maxGridCols   = 6
	minSplitRatio = 0.1
	maxSplitRatio = 0.9
	defSplitRatio = 0.5
	maxNodeOpts   = 64
	maxMessage    = 4 << 10
	maxGap, maxG  = 64, 100
	maxOption     = 320
	// A chart's bounds: a few series of a few hundred points, labels as
	// short as an axis shows them.
	maxSeries      = 4
	maxPoints      = 200
	maxChartPoints = 600
	maxPieSlices   = 16
	maxLabel       = 32
	maxSeriesName  = 64
	maxChartValue  = 1e15
	// A graph canvas's bounds.
	maxGraphNodes    = 120
	maxGraphEdges    = 400
	maxGraphID       = 128
	maxGraphLabel    = 128
	maxGraphGroup    = 64
	maxGraphSubtitle = 160
	maxGraphWeight   = 1e6
	minGraphHeight   = 120
	maxGraphHeight   = 1200
	// Badges, menus, context menus, and dag bounds.
	maxBadges       = 8
	maxBadgeText    = 32
	maxContextArg   = 256
	maxPlaceholder  = 256
	maxMenuDepth    = 2
	maxDagRows      = 1000
	maxDagID        = 64
	maxDagParents   = 8
	maxDagText      = 320
	maxDagDetail    = 320
	maxDagMeta      = 128
	maxDagRowBadges = 6
)

var (
	iconName      = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	messageName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	languageTag   = regexp.MustCompile(`^[a-z0-9+#-]{0,24}$`)
	dragGroupName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// Node is a validated node of a UI tree.
type Node struct {
	ID          string       `json:"id,omitempty"`
	Kind        string       `json:"kind,omitempty"`
	Text        string       `json:"text,omitempty"`
	Tone        string       `json:"tone,omitempty"`
	Variant     string       `json:"variant,omitempty"`
	Icon        string       `json:"icon,omitempty"`
	Weight      string       `json:"weight,omitempty"`
	Size        string       `json:"size,omitempty"`
	Value       string       `json:"value,omitempty"`
	Checked     bool         `json:"checked,omitempty"`
	Options     []string     `json:"options,omitempty"`
	Progress    float64      `json:"progress,omitempty"`
	Language    string       `json:"language,omitempty"`
	Placeholder string       `json:"placeholder,omitempty"`
	Disabled    bool         `json:"disabled,omitempty"`
	Grow        float64      `json:"grow,omitempty"`
	Gap         float64      `json:"gap,omitempty"`
	Columns     int          `json:"columns,omitempty"`
	Ratio       float64      `json:"ratio,omitempty"`
	Fill        bool         `json:"fill,omitempty"`
	Tap         bool         `json:"tap,omitempty"`
	Change      bool         `json:"change,omitempty"`
	Drag        string       `json:"drag,omitempty"`
	Drop        bool         `json:"drop,omitempty"`
	DragGroup   string       `json:"dragGroup,omitempty"`
	DropAccept  []string     `json:"dropAccept,omitempty"`
	Direction   string       `json:"direction,omitempty"`
	MaxHeight   float64      `json:"maxHeight,omitempty"`
	Children    []*Node      `json:"children,omitempty"`
	Chart       string       `json:"chart,omitempty"`
	Series      []*Series    `json:"series,omitempty"`
	Labels      []string     `json:"labels,omitempty"`
	GraphNodes  []*GraphNode `json:"graphNodes,omitempty"`
	GraphEdges  []*GraphEdge `json:"graphEdges,omitempty"`
	Badges      []*Badge     `json:"badges,omitempty"`
	Check       string       `json:"check,omitempty"`
	Checks      bool         `json:"checks,omitempty"`
	ContextMenu string       `json:"contextMenu,omitempty"`
	ContextArg  string       `json:"contextArg,omitempty"`
	Rows        []*Row       `json:"rows,omitempty"`
}

// Series is a series of a chart node.
type Series struct {
	Name   string    `json:"name,omitempty"`
	Tone   string    `json:"tone,omitempty"`
	Values []float64 `json:"values,omitempty"`
}

// GraphNode is a node in a declarative interactive graph canvas.
type GraphNode struct {
	ID       string  `json:"id,omitempty"`
	Label    string  `json:"label,omitempty"`
	Group    string  `json:"group,omitempty"`
	Tone     string  `json:"tone,omitempty"`
	Subtitle string  `json:"subtitle,omitempty"`
	Weight   float64 `json:"weight,omitempty"`
}

// GraphEdge is an edge connecting two GraphNodes in a graph canvas.
type GraphEdge struct {
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Label  string `json:"label,omitempty"`
	Tone   string `json:"tone,omitempty"`
	Dashed bool   `json:"dashed,omitempty"`
}

// Badge is a small trailing tag on a node or dag row.
type Badge struct {
	Text    string `json:"text,omitempty"`
	Tone    string `json:"tone,omitempty"`
	Variant string `json:"variant,omitempty"`
	Icon    string `json:"icon,omitempty"`
}

// Row is one data-driven row of a dag node.
type Row struct {
	ID      string   `json:"id,omitempty"`
	Parents []string `json:"parents,omitempty"`
	Text    string   `json:"text,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	Meta    string   `json:"meta,omitempty"`
	Badges  []*Badge `json:"badges,omitempty"`
	Tone    string   `json:"tone,omitempty"`
	Strong  bool     `json:"strong,omitempty"`
	Icon    string   `json:"icon,omitempty"`
}

// rawNode is a node as the extension JSON writes it.
type rawNode struct {
	Kind        string          `json:"kind"`
	Key         string          `json:"key"`
	Text        string          `json:"text"`
	Tone        string          `json:"tone"`
	Variant     string          `json:"variant"`
	Icon        string          `json:"icon"`
	Weight      string          `json:"weight"`
	Size        string          `json:"size"`
	Value       string          `json:"value"`
	Checked     bool            `json:"checked"`
	Options     []string        `json:"options"`
	Progress    float64         `json:"progress"`
	Language    string          `json:"language"`
	Placeholder string          `json:"placeholder"`
	Disabled    bool            `json:"disabled"`
	Grow        float64         `json:"grow"`
	Gap         float64         `json:"gap"`
	Columns     int             `json:"columns"`
	Ratio       *float64        `json:"ratio"`
	Fill        bool            `json:"fill"`
	OnTap       json.RawMessage `json:"onTap"`
	OnChange    json.RawMessage `json:"onChange"`
	OnSubmit    json.RawMessage `json:"onSubmit"`
	OnLink      json.RawMessage `json:"onLink"`
	Drag        string          `json:"drag"`
	DragGroup   string          `json:"dragGroup"`
	OnDrop      json.RawMessage `json:"onDrop"`
	DropAccept  []string        `json:"dropAccept"`
	Direction   string          `json:"direction"`
	MaxHeight   float64         `json:"maxHeight"`
	Children    []*rawNode      `json:"children"`
	Chart       string          `json:"chart"`
	Series      []*rawSeries    `json:"series"`
	Labels      []string        `json:"labels"`
	GraphNodes  []*rawGraphNode `json:"graphNodes"`
	GraphEdges  []*rawGraphEdge `json:"graphEdges"`
	Badges      []*rawBadge     `json:"badges"`
	Check       string          `json:"check"`
	OnCheck     json.RawMessage `json:"onCheck"`
	ContextMenu string          `json:"contextMenu"`
	ContextArg  string          `json:"contextArg"`
	Rows        []*rawRow       `json:"rows"`
}

type rawSeries struct {
	Name   string     `json:"name"`
	Tone   string     `json:"tone"`
	Values []*float64 `json:"values"`
}

type rawGraphNode struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Group    string   `json:"group"`
	Tone     string   `json:"tone"`
	Subtitle string   `json:"subtitle"`
	Weight   *float64 `json:"weight"`
}

type rawGraphEdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Label  string `json:"label"`
	Tone   string `json:"tone"`
	Dashed bool   `json:"dashed"`
}

type rawBadge struct {
	Text    string `json:"text"`
	Tone    string `json:"tone"`
	Variant string `json:"variant"`
	Icon    string `json:"icon"`
}

type rawRow struct {
	ID      string      `json:"id"`
	Parents []string    `json:"parents"`
	Text    string      `json:"text"`
	Detail  string      `json:"detail"`
	Meta    string      `json:"meta"`
	Badges  []*rawBadge `json:"badges"`
	Tone    string      `json:"tone"`
	Strong  bool        `json:"strong"`
	Icon    string      `json:"icon"`
}

// actions are what a node's events send: each a message, the JSON array
// of its name and arguments.
type actions struct{ tap, change, submit, drop, check json.RawMessage }

// Tree is a tree, read: the validated Node tree and its nodes' messages by
// node id.
type Tree struct {
	Root            *Node
	actions         map[string]actions
	itemContextMenu map[string]string
	contextArgs     map[string]map[string]bool
}

// Read reads and strictly validates a tree's JSON, checking icons against
// the bundled Lucide icon set.
func Read(data []byte) (*Tree, error) {
	return ReadWith(data, hasLucideIcon)
}

func hasLoneSurrogateEscape(data []byte) bool {
	inString := false
	for i := 0; i < len(data); {
		b := data[i]
		if !inString {
			if b == '"' {
				inString = true
			}
			i++
			continue
		}
		if b == '"' {
			inString = false
			i++
			continue
		}
		if b != '\\' {
			i++
			continue
		}
		if i+1 >= len(data) {
			return false
		}
		if data[i+1] != 'u' {
			i += 2
			continue
		}
		if i+6 > len(data) {
			i += 2
			continue
		}
		u1, ok := parseHex4(data[i+2 : i+6])
		if !ok {
			i += 2
			continue
		}
		if u1 >= 0xD800 && u1 <= 0xDBFF {
			if i+12 <= len(data) && data[i+6] == '\\' && data[i+7] == 'u' {
				if u2, ok2 := parseHex4(data[i+8 : i+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
					i += 12
					continue
				}
			}
			return true
		}
		if u1 >= 0xDC00 && u1 <= 0xDFFF {
			return true
		}
		i += 6
	}
	return false
}

func parseHex4(b []byte) (uint16, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var v uint16
	for i := range 4 {
		c := b[i]
		var nib uint16
		switch {
		case c >= '0' && c <= '9':
			nib = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			nib = uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			nib = uint16(c-'A') + 10
		default:
			return 0, false
		}
		v = (v << 4) | nib
	}
	return v, true
}

// ReadWith reads and strictly validates a tree's JSON using iconLookup to
// validate non-empty icon names. If iconLookup is nil, hasLucideIcon is used.
func ReadWith(data []byte, iconLookup func(string) bool) (*Tree, error) {
	if iconLookup == nil {
		iconLookup = hasLucideIcon
	}
	if len(data) > maxTreeJSON {
		return nil, fmt.Errorf("the tree is over %d KiB of JSON", maxTreeJSON>>10)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("the tree is not valid UTF-8")
	}
	if hasLoneSurrogateEscape(data) {
		return nil, fmt.Errorf("the tree contains an unpaired UTF-16 surrogate")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var root rawNode
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("the tree does not read: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("the tree does not read: more after it")
	}
	if root.Key != "" {
		if len(root.Key) > maxKey || strings.ContainsAny(root.Key, "/#") || strings.ContainsFunc(root.Key, Spoofing) {
			return nil, fmt.Errorf("the root: key %q is over %d bytes or holds / or #", root.Key, maxKey)
		}
	}
	r := &treeReader{
		t: &Tree{
			actions:         map[string]actions{},
			itemContextMenu: map[string]string{},
			contextArgs:     map[string]map[string]bool{},
		},
		contextMenus: map[string]string{},
		iconLookup:   iconLookup,
	}
	n, err := r.node(&root, "", 1, 0, "")
	if err != nil {
		return nil, err
	}
	for _, ref := range r.contextRefs {
		if _, ok := r.contextMenus[ref.menu]; !ok {
			return nil, fmt.Errorf("%s: unknown context menu %q", ref.where, ref.menu)
		}
	}
	r.t.Root = n
	return r.t, nil
}

type contextRef struct {
	where string
	menu  string
}

type treeReader struct {
	t            *Tree
	nodes        int
	text         int
	dialogs      int
	contextMenus map[string]string
	contextRefs  []contextRef
	iconLookup   func(string) bool
}

func (r *treeReader) validIcon(name string) bool {
	if len(name) > 48 || !iconName.MatchString(name) {
		return false
	}
	return r.iconLookup(name)
}

func (r *treeReader) node(j *rawNode, id string, depth, menuDepth int, ctxMenuKey string) (*Node, error) {
	if j == nil {
		return nil, fmt.Errorf("%s: a node is null", where(id))
	}
	r.nodes++
	if r.nodes > maxNodes {
		return nil, fmt.Errorf("the tree has more than %d nodes", maxNodes)
	}
	if depth > maxDepth {
		return nil, fmt.Errorf("the tree is deeper than %d", maxDepth)
	}
	if !slices.Contains(Kinds, j.Kind) {
		return nil, fmt.Errorf("%s: %q is not a kind of node (%s)", where(id), j.Kind, strings.Join(Kinds, ", "))
	}
	if !slices.Contains(Tones, j.Tone) {
		return nil, fmt.Errorf("%s: tone %q is not a colour token (%s)", where(id), j.Tone, strings.Join(Tones[1:], ", "))
	}
	if j.Variant != "" {
		allowed := variantsOf[j.Kind]
		if len(allowed) == 0 {
			return nil, fmt.Errorf("%s: a %s takes no variant", where(id), j.Kind)
		}
		if !slices.Contains(allowed, j.Variant) {
			return nil, fmt.Errorf("%s: a %s takes no variant %q (%s)", where(id), j.Kind, j.Variant, strings.Join(allowed, ", "))
		}
	}
	if j.Weight != "" && j.Weight != "medium" && j.Weight != "semibold" {
		return nil, fmt.Errorf("%s: weight %q is not medium or semibold", where(id), j.Weight)
	}
	if j.Size != "" && j.Size != "small" && j.Size != "large" {
		return nil, fmt.Errorf("%s: size %q is not small or large", where(id), j.Size)
	}
	if j.Icon != "" && !r.validIcon(j.Icon) {
		return nil, fmt.Errorf("%s: icon %q is not a bundled Lucide icon", where(id), j.Icon)
	}
	if j.Kind == KindIcon && j.Icon == "" {
		return nil, fmt.Errorf("%s: an icon names its icon", where(id))
	}
	if j.Kind == KindEmpty && strings.TrimSpace(j.Text) == "" {
		return nil, fmt.Errorf("%s: an empty state says what is empty", where(id))
	}
	if j.Kind == KindButton && j.Text == "" && j.Icon == "" {
		return nil, fmt.Errorf("%s: a button requires text or icon", where(id))
	}
	if depth == 1 && j.Kind == KindTreeItem {
		return nil, fmt.Errorf("%s: a tree_item must be inside a tree", where(id))
	}
	if j.Kind == KindMenu {
		if j.Variant == "context" {
			if menuDepth > 0 {
				return nil, fmt.Errorf("%s: a context menu cannot be nested inside another menu", where(id))
			}
			if j.Key == "" || len(j.Key) > maxKey || strings.ContainsAny(j.Key, "/#") || strings.ContainsFunc(j.Key, Spoofing) {
				return nil, fmt.Errorf("%s: a context menu requires a valid key", where(id))
			}
			if _, dup := r.contextMenus[j.Key]; dup {
				return nil, fmt.Errorf("%s: duplicate context menu key %q", where(id), j.Key)
			}
			r.contextMenus[j.Key] = id
			ctxMenuKey = j.Key
		} else if j.Text == "" && j.Icon == "" {
			return nil, fmt.Errorf("%s: a menu requires text or icon", where(id))
		}
		menuDepth++
		if menuDepth > maxMenuDepth {
			return nil, fmt.Errorf("%s: menu nesting exceeds depth %d", where(id), maxMenuDepth)
		}
	}
	if j.Kind == KindMenuItem {
		if menuDepth == 0 {
			return nil, fmt.Errorf("%s: a menu_item must be inside a menu", where(id))
		}
		if j.Text == "" {
			return nil, fmt.Errorf("%s: a menu_item requires text", where(id))
		}
		if ctxMenuKey != "" {
			r.t.itemContextMenu[id] = ctxMenuKey
		}
	}
	if j.Kind == KindDialog {
		r.dialogs++
		if r.dialogs > 1 {
			return nil, fmt.Errorf("%s: a tree may contain at most one dialog", where(id))
		}
	}
	if !slices.Contains(Checks, j.Check) {
		return nil, fmt.Errorf("%s: check %q is not on, off or mixed", where(id), j.Check)
	}
	if j.Check != "" && j.Kind != KindCheckbox && j.Kind != KindTreeItem {
		return nil, fmt.Errorf("%s: only a checkbox or tree_item takes check", where(id))
	}
	checkVal := j.Check
	if j.Kind == KindCheckbox && checkVal == "" {
		checkVal = "off"
	}
	if j.Kind != KindGrid && j.Columns != 0 {
		return nil, fmt.Errorf("%s: only a grid node takes columns", where(id))
	}
	if j.Kind == KindGrid && (j.Columns < 1 || j.Columns > maxGridCols) {
		return nil, fmt.Errorf("%s: a grid takes 1 to %d columns", where(id), maxGridCols)
	}
	var ratio float64
	if j.Kind != KindSplit && j.Ratio != nil {
		return nil, fmt.Errorf("%s: only a split node takes ratio", where(id))
	}
	if j.Kind == KindSplit {
		if j.Ratio == nil {
			ratio = defSplitRatio
		} else {
			if !finite(*j.Ratio, minSplitRatio, maxSplitRatio) {
				return nil, fmt.Errorf("%s: ratio must be from %.1f to %.1f", where(id), minSplitRatio, maxSplitRatio)
			}
			ratio = *j.Ratio
		}
	}
	if j.Fill && (depth != 1 || (j.Kind != KindColumn && j.Kind != KindRow && j.Kind != KindSplit)) {
		return nil, fmt.Errorf("%s: fill is only allowed on a root column, row, or split", where(id))
	}
	if !languageTag.MatchString(j.Language) {
		return nil, fmt.Errorf("%s: language %q is not a language's name", where(id), j.Language)
	}
	if !finite(j.Progress, 0, 1) || !finite(j.Grow, 0, maxG) || !finite(j.Gap, 0, maxGap) {
		return nil, fmt.Errorf("%s: progress is from 0 to 1, grow from 0 to %d, gap from 0 to %d", where(id), maxG, maxGap)
	}
	limit := maxNodeText
	if j.Kind == KindMarkdown || j.Kind == KindCode {
		limit = maxLongText
	}
	for _, s := range []string{j.Text, j.Value, j.Placeholder} {
		if len(s) > limit {
			return nil, fmt.Errorf("%s: text over %d KiB", where(id), limit>>10)
		}
		r.text += len(s)
	}
	if len(j.Options) > maxNodeOpts {
		return nil, fmt.Errorf("%s: more than %d options", where(id), maxNodeOpts)
	}
	for _, o := range j.Options {
		if len(o) > maxOption {
			return nil, fmt.Errorf("%s: an option is too long", where(id))
		}
		if strings.ContainsFunc(o, Spoofing) {
			return nil, fmt.Errorf("%s: option holds control or reordering characters", where(id))
		}
		r.text += len(o)
	}
	if r.text > maxTreeText {
		return nil, fmt.Errorf("the tree holds more than %d KiB of text", maxTreeText>>10)
	}
	if j.Kind != KindMarkdown && j.Kind != KindCode && strings.ContainsFunc(j.Text, spoofingInline) {
		return nil, fmt.Errorf("%s: text holds control or reordering characters", where(id))
	}
	if strings.ContainsFunc(j.Placeholder, spoofingInline) {
		return nil, fmt.Errorf("%s: placeholder holds control or reordering characters", where(id))
	}
	if utf8.RuneCountInString(j.Placeholder) > maxPlaceholder {
		return nil, fmt.Errorf("%s: placeholder is over %d characters", where(id), maxPlaceholder)
	}
	if strings.ContainsFunc(j.Value, spoofingInline) {
		return nil, fmt.Errorf("%s: value holds control or reordering characters", where(id))
	}
	if j.Drag != "" {
		if len(j.Drag) > maxDrag || strings.ContainsFunc(j.Drag, Spoofing) {
			return nil, fmt.Errorf("%s: drag payload is over %d bytes or holds control or reordering characters", where(id), maxDrag)
		}
		r.text += len(j.Drag)
	}
	if j.DragGroup != "" {
		if j.Drag == "" {
			return nil, fmt.Errorf("%s: dragGroup requires drag", where(id))
		}
		if len(j.DragGroup) > maxDragGroup || !dragGroupName.MatchString(j.DragGroup) {
			return nil, fmt.Errorf("%s: invalid dragGroup %q", where(id), j.DragGroup)
		}
		r.text += len(j.DragGroup)
	}
	if len(j.DropAccept) > maxDropAccept {
		return nil, fmt.Errorf("%s: more than %d dropAccept groups", where(id), maxDropAccept)
	}
	for _, g := range j.DropAccept {
		if len(g) > maxDragGroup || !dragGroupName.MatchString(g) {
			return nil, fmt.Errorf("%s: invalid dropAccept group %q", where(id), g)
		}
		r.text += len(g)
	}
	if j.Direction != "" {
		switch j.Kind {
		case KindScroll:
			if j.Direction != "vertical" && j.Direction != "horizontal" {
				return nil, fmt.Errorf("%s: direction %q is not vertical or horizontal", where(id), j.Direction)
			}
		case KindSplit:
			if j.Direction != "vertical" && j.Direction != "horizontal" && j.Direction != "auto" {
				return nil, fmt.Errorf("%s: direction %q is not vertical, horizontal or auto", where(id), j.Direction)
			}
		default:
			return nil, fmt.Errorf("%s: only a scroll or split node takes direction", where(id))
		}
	}
	if j.MaxHeight != 0 {
		switch j.Kind {
		case KindScroll, KindDag:
			if !finite(j.MaxHeight, 0, maxScrollH) {
				return nil, fmt.Errorf("%s: maxHeight is from 0 to %d", where(id), maxScrollH)
			}
		case KindGraph:
			if !finite(j.MaxHeight, minGraphHeight, maxGraphHeight) {
				return nil, fmt.Errorf("%s: graph maxHeight is from %d to %d", where(id), minGraphHeight, maxGraphHeight)
			}
		default:
			return nil, fmt.Errorf("%s: only a scroll, graph or dag node takes maxHeight", where(id))
		}
	}
	if j.ContextMenu != "" {
		if len(j.ContextMenu) > maxKey || strings.ContainsAny(j.ContextMenu, "/#") || strings.ContainsFunc(j.ContextMenu, Spoofing) {
			return nil, fmt.Errorf("%s: invalid contextMenu %q", where(id), j.ContextMenu)
		}
		r.text += len(j.ContextMenu)
		r.contextRefs = append(r.contextRefs, contextRef{where: where(id), menu: j.ContextMenu})
	}
	if j.ContextArg != "" {
		if j.ContextMenu == "" {
			return nil, fmt.Errorf("%s: contextArg requires contextMenu", where(id))
		}
		if utf8.RuneCountInString(j.ContextArg) > maxContextArg || strings.ContainsFunc(j.ContextArg, Spoofing) {
			return nil, fmt.Errorf("%s: contextArg is over %d characters or holds control or reordering characters", where(id), maxContextArg)
		}
		r.text += len(j.ContextArg)
	}
	if r.text > maxTreeText {
		return nil, fmt.Errorf("the tree holds more than %d KiB of text", maxTreeText>>10)
	}
	n := &Node{
		ID: id, Kind: j.Kind, Text: j.Text, Tone: j.Tone, Variant: j.Variant, Icon: j.Icon, Weight: j.Weight, Size: j.Size,
		Value: j.Value, Checked: j.Checked, Options: j.Options, Progress: j.Progress, Language: j.Language,
		Disabled: j.Disabled, Grow: j.Grow, Gap: j.Gap, Columns: j.Columns, Ratio: ratio, Fill: j.Fill,
		Drag: j.Drag, DragGroup: j.DragGroup, DropAccept: j.DropAccept, Direction: j.Direction, MaxHeight: j.MaxHeight,
		Check: checkVal, ContextMenu: j.ContextMenu, ContextArg: j.ContextArg,
	}
	if (j.Kind == KindInput || j.Kind == KindTextarea) && n.Text == "" {
		n.Text = j.Placeholder
	}
	if j.Placeholder != "" {
		switch j.Kind {
		case KindInput, KindTextarea, KindButton, KindMenu, KindTreeItem, KindCheckbox, KindIcon, KindPill, KindChip:
			n.Placeholder = j.Placeholder
		}
	}
	if j.Kind == KindTable {
		if len(j.Labels) > maxTableCols {
			return nil, fmt.Errorf("%s: a table has at most %d columns", where(id), maxTableCols)
		}
		for _, h := range j.Labels {
			if len(h) > maxOption || strings.ContainsFunc(h, Spoofing) {
				return nil, fmt.Errorf("%s: invalid table header %q", where(id), h)
			}
			r.text += len(h)
		}
		if r.text > maxTreeText {
			return nil, fmt.Errorf("the tree holds more than %d KiB of text", maxTreeText>>10)
		}
		n.Labels = j.Labels
	}
	if len(j.Badges) > 0 {
		badges, err := r.badges(j.Badges, maxBadges, where(id))
		if err != nil {
			return nil, err
		}
		n.Badges = badges
	}
	if err := r.chart(j, n, id); err != nil {
		return nil, err
	}
	if err := r.graph(j, n, id); err != nil {
		return nil, err
	}
	if err := r.dag(j, n, id); err != nil {
		return nil, err
	}
	if j.ContextMenu != "" {
		args := r.t.contextArgs[j.ContextMenu]
		if args == nil {
			args = map[string]bool{}
			r.t.contextArgs[j.ContextMenu] = args
		}
		if j.Kind == KindDag {
			for _, row := range n.Rows {
				args[row.ID] = true
			}
			if j.ContextArg != "" {
				args[j.ContextArg] = true
			}
		} else {
			args[j.ContextArg] = true
		}
	}
	var a actions
	var linkMsg json.RawMessage
	var err error
	if a.tap, err = message(j.OnTap); err != nil {
		return nil, fmt.Errorf("%s: onTap: %w", where(id), err)
	}
	if a.change, err = message(j.OnChange); err != nil {
		return nil, fmt.Errorf("%s: onChange: %w", where(id), err)
	}
	if a.submit, err = message(j.OnSubmit); err != nil {
		return nil, fmt.Errorf("%s: onSubmit: %w", where(id), err)
	}
	if a.drop, err = message(j.OnDrop); err != nil {
		return nil, fmt.Errorf("%s: onDrop: %w", where(id), err)
	}
	if a.check, err = message(j.OnCheck); err != nil {
		return nil, fmt.Errorf("%s: onCheck: %w", where(id), err)
	}
	if linkMsg, err = message(j.OnLink); err != nil {
		return nil, fmt.Errorf("%s: onLink: %w", where(id), err)
	}
	if linkMsg != nil && j.Kind != KindMarkdown {
		return nil, fmt.Errorf("%s: only a markdown node takes onLink", where(id))
	}
	if a.check != nil {
		if j.Kind != KindTreeItem {
			return nil, fmt.Errorf("%s: only a tree_item takes onCheck", where(id))
		}
		if j.Check == "" {
			return nil, fmt.Errorf("%s: onCheck requires check", where(id))
		}
	}
	switch j.Kind {
	case KindInput, KindTextarea, KindToggle, KindSelect, KindTabs, KindBreadcrumb, KindGraph, KindCheckbox, KindDialog, KindDag:
		if a.tap != nil {
			return nil, fmt.Errorf("%s: a %s takes onChange, not onTap", where(id), j.Kind)
		}
		if j.Drag != "" || a.drop != nil {
			return nil, fmt.Errorf("%s: a %s does not take drag or onDrop", where(id), j.Kind)
		}
	case KindCollapsible:
		if a.tap != nil {
			return nil, fmt.Errorf("%s: a collapsible takes onChange, not onTap", where(id))
		}
	case KindTreeItem:
		// tree_item may take onTap (select), onChange (expand/collapse), onCheck (tri-state checkbox), drag, and onDrop.
	case KindMenuItem:
		if a.change != nil || a.submit != nil {
			return nil, fmt.Errorf("%s: a menu_item takes onTap, not onChange", where(id))
		}
		if j.Drag != "" || a.drop != nil {
			return nil, fmt.Errorf("%s: a menu_item does not take drag or onDrop", where(id))
		}
	case KindMarkdown:
		if a.tap != nil || a.change != nil || a.submit != nil || a.drop != nil {
			return nil, fmt.Errorf("%s: a markdown takes onLink, not onTap/onChange/onSubmit/onDrop", where(id))
		}
		if j.Drag != "" {
			return nil, fmt.Errorf("%s: a markdown does not take drag", where(id))
		}
		a.change = linkMsg
	case KindDivider, KindProgress, KindCode, KindChart, KindMenu, KindEmpty:
		if a.tap != nil || a.change != nil || a.submit != nil || a.drop != nil {
			return nil, fmt.Errorf("%s: a %s sends no messages", where(id), j.Kind)
		}
		if j.Drag != "" {
			return nil, fmt.Errorf("%s: a %s does not take drag", where(id), j.Kind)
		}
	default:
		if a.change != nil || a.submit != nil {
			return nil, fmt.Errorf("%s: a %s takes onTap, not onChange", where(id), j.Kind)
		}
	}
	if j.Kind == KindTabs {
		if len(j.Options) == 0 {
			return nil, fmt.Errorf("%s: tabs requires at least one option", where(id))
		}
		if j.Value != "" && !slices.Contains(j.Options, j.Value) {
			return nil, fmt.Errorf("%s: tabs value %q is not one of its options", where(id), j.Value)
		}
	}
	if j.Kind == KindBreadcrumb && len(j.Options) == 0 {
		return nil, fmt.Errorf("%s: breadcrumb requires at least one option", where(id))
	}
	if a.submit != nil && j.Kind != KindInput && j.Kind != KindTextarea {
		return nil, fmt.Errorf("%s: only an input or textarea takes onSubmit", where(id))
	}
	if len(j.DropAccept) > 0 && a.drop == nil {
		return nil, fmt.Errorf("%s: dropAccept requires onDrop", where(id))
	}
	n.Tap, n.Change, n.Drop, n.Checks = a.tap != nil, a.change != nil || a.submit != nil, a.drop != nil, a.check != nil
	if n.Tap || n.Change || n.Drop || n.Checks {
		r.t.actions[id] = a
	}
	container := j.Kind == KindColumn || j.Kind == KindRow || j.Kind == KindStack || j.Kind == KindCard ||
		j.Kind == KindScroll || j.Kind == KindWrap || j.Kind == KindGrid || j.Kind == KindSplit ||
		j.Kind == KindCollapsible || j.Kind == KindTree || j.Kind == KindTreeItem || j.Kind == KindList ||
		j.Kind == KindTable || j.Kind == KindMenu || j.Kind == KindDialog || j.Kind == KindEmpty
	if !container && len(j.Children) > 0 {
		return nil, fmt.Errorf("%s: a %s holds no children", where(id), j.Kind)
	}
	if j.Kind == KindSplit && len(j.Children) != 2 {
		return nil, fmt.Errorf("%s: a split holds exactly 2 children, got %d", where(id), len(j.Children))
	}
	if j.Kind == KindTable {
		for i, c := range j.Children {
			if c != nil && c.Kind != KindRow {
				return nil, fmt.Errorf("%s: table child %d must be a row, got %q", where(id), i, c.Kind)
			}
		}
	}
	if j.Kind == KindTree || j.Kind == KindTreeItem {
		for i, c := range j.Children {
			if c != nil && c.Kind != KindTreeItem {
				return nil, fmt.Errorf("%s: %s child %d must be a tree_item, got %q", where(id), j.Kind, i, c.Kind)
			}
		}
	}
	if j.Kind == KindMenu {
		for i, c := range j.Children {
			if c != nil && c.Kind != KindMenuItem && c.Kind != KindDivider && c.Kind != KindMenu {
				return nil, fmt.Errorf("%s: menu child %d must be a menu_item, divider or menu, got %q", where(id), i, c.Kind)
			}
		}
	}
	keys := map[string]bool{}
	for i, c := range j.Children {
		if c == nil {
			return nil, fmt.Errorf("%s: child %d is null", where(id), i)
		}
		if c.Kind == KindTreeItem && j.Kind != KindTree && j.Kind != KindTreeItem {
			return nil, fmt.Errorf("%s: tree_item child %d must be inside a tree or tree_item", where(id), i)
		}
		if c.Kind == KindMenuItem && j.Kind != KindMenu {
			return nil, fmt.Errorf("%s: menu_item child %d must be inside a menu", where(id), i)
		}
		k := c.Key
		if k == "" {
			k = fmt.Sprintf("#%d", i)
		} else if len(k) > maxKey || strings.ContainsAny(k, "/#") || strings.ContainsFunc(k, Spoofing) {
			return nil, fmt.Errorf("%s: key %q is over %d bytes or holds / or #", where(id), k, maxKey)
		}
		if keys[k] {
			return nil, fmt.Errorf("%s: two children have the key %q", where(id), k)
		}
		keys[k] = true
		child, err := r.node(c, id+"/"+k, depth+1, menuDepth, ctxMenuKey)
		if err != nil {
			return nil, err
		}
		n.Children = append(n.Children, child)
	}
	return n, nil
}

// chart reads a chart node's chart, series and labels into n, and
// refuses them on any other node.
func (r *treeReader) chart(j *rawNode, n *Node, id string) error {
	if j.Kind != KindChart {
		if j.Chart != "" || len(j.Series) > 0 || (len(j.Labels) > 0 && j.Kind != KindTable) {
			return fmt.Errorf("%s: only a chart has chart, series or labels", where(id))
		}
		return nil
	}
	if !slices.Contains(Charts, j.Chart) {
		return fmt.Errorf("%s: chart %q is not one of %s", where(id), j.Chart, strings.Join(Charts, ", "))
	}
	radial := j.Chart == "donut" || j.Chart == "pie"
	if radial {
		if len(j.Series) != 1 {
			return fmt.Errorf("%s: a %s chart has 1 series", where(id), j.Chart)
		}
	} else if len(j.Series) == 0 || len(j.Series) > maxSeries {
		return fmt.Errorf("%s: a chart has 1 to %d series", where(id), maxSeries)
	}
	points := 0
	for i, sj := range j.Series {
		if sj == nil {
			return fmt.Errorf("%s: series %d is null", where(id), i)
		}
		if !slices.Contains(Tones, sj.Tone) {
			return fmt.Errorf("%s: series %d: tone %q is not a colour token", where(id), i, sj.Tone)
		}
		if len(sj.Name) > maxSeriesName || strings.ContainsFunc(sj.Name, Spoofing) {
			return fmt.Errorf("%s: series %d: a name is at most %d bytes, without control or reordering characters", where(id), i, maxSeriesName)
		}
		if radial {
			if len(sj.Values) == 0 || len(sj.Values) > maxPieSlices {
				return fmt.Errorf("%s: a %s chart has 1 to %d values", where(id), j.Chart, maxPieSlices)
			}
			if len(j.Labels) != len(sj.Values) {
				return fmt.Errorf("%s: a %s chart requires %d labels matching its values", where(id), j.Chart, len(sj.Values))
			}
		} else {
			if len(sj.Values) == 0 || len(sj.Values) > maxPoints {
				return fmt.Errorf("%s: series %d has 1 to %d values", where(id), i, maxPoints)
			}
			if len(j.Labels) > 0 && len(sj.Values) != len(j.Labels) {
				return fmt.Errorf("%s: series %d has %d values for %d labels", where(id), i, len(sj.Values), len(j.Labels))
			}
		}
		points += len(sj.Values)
		s := &Series{Name: sj.Name, Tone: sj.Tone, Values: make([]float64, len(sj.Values))}
		for k, v := range sj.Values {
			lo := -maxChartValue
			if radial {
				lo = 0
			}
			if v == nil || !finite(*v, lo, maxChartValue) {
				if radial {
					return fmt.Errorf("%s: series %d: value %d is not a finite non-negative number", where(id), i, k)
				}
				return fmt.Errorf("%s: series %d: value %d is not a finite number", where(id), i, k)
			}
			s.Values[k] = *v
		}
		r.text += len(sj.Name)
		n.Series = append(n.Series, s)
	}
	if points > maxChartPoints {
		return fmt.Errorf("%s: a chart has at most %d points in all", where(id), maxChartPoints)
	}
	if len(j.Labels) > maxPoints {
		return fmt.Errorf("%s: a chart has at most %d labels", where(id), maxPoints)
	}
	for _, l := range j.Labels {
		if len(l) > maxLabel || strings.ContainsFunc(l, Spoofing) {
			return fmt.Errorf("%s: a label is at most %d bytes, without control or reordering characters", where(id), maxLabel)
		}
		r.text += len(l)
	}
	if r.text > maxTreeText {
		return fmt.Errorf("the tree holds more than %d KiB of text", maxTreeText>>10)
	}
	n.Chart, n.Labels = j.Chart, j.Labels
	return nil
}

// graph reads a graph node's graphNodes and graphEdges into n, and refuses
// them on any other node.
func (r *treeReader) graph(j *rawNode, n *Node, id string) error {
	if j.Kind != KindGraph {
		if len(j.GraphNodes) > 0 || len(j.GraphEdges) > 0 {
			return fmt.Errorf("%s: only a graph has graphNodes or graphEdges", where(id))
		}
		return nil
	}
	if len(j.GraphNodes) > maxGraphNodes {
		return fmt.Errorf("%s: a graph has at most %d nodes", where(id), maxGraphNodes)
	}
	if len(j.GraphEdges) > maxGraphEdges {
		return fmt.Errorf("%s: a graph has at most %d edges", where(id), maxGraphEdges)
	}
	nodeIDs := make(map[string]bool, len(j.GraphNodes))
	for i, gn := range j.GraphNodes {
		if gn == nil {
			return fmt.Errorf("%s: graph node %d is null", where(id), i)
		}
		if gn.ID == "" || len(gn.ID) > maxGraphID || strings.ContainsFunc(gn.ID, Spoofing) {
			return fmt.Errorf("%s: graph node %d has invalid id %q", where(id), i, gn.ID)
		}
		if nodeIDs[gn.ID] {
			return fmt.Errorf("%s: graph node id %q is duplicated", where(id), gn.ID)
		}
		nodeIDs[gn.ID] = true
		if gn.Label == "" || len(gn.Label) > maxGraphLabel || strings.ContainsFunc(gn.Label, Spoofing) {
			return fmt.Errorf("%s: graph node %q has invalid label", where(id), gn.ID)
		}
		if len(gn.Group) > maxGraphGroup || strings.ContainsFunc(gn.Group, Spoofing) {
			return fmt.Errorf("%s: graph node %q has invalid group", where(id), gn.ID)
		}
		if !slices.Contains(Tones, gn.Tone) {
			return fmt.Errorf("%s: graph node %q: tone %q is not a colour token", where(id), gn.ID, gn.Tone)
		}
		if len(gn.Subtitle) > maxGraphSubtitle || strings.ContainsFunc(gn.Subtitle, Spoofing) {
			return fmt.Errorf("%s: graph node %q has invalid subtitle", where(id), gn.ID)
		}
		w := 1.0
		if gn.Weight != nil {
			if !finite(*gn.Weight, 0, maxGraphWeight) || *gn.Weight <= 0 {
				return fmt.Errorf("%s: graph node %q: weight must be a finite positive number", where(id), gn.ID)
			}
			w = *gn.Weight
		}
		r.text += len(gn.ID) + len(gn.Label) + len(gn.Group) + len(gn.Subtitle)
		n.GraphNodes = append(n.GraphNodes, &GraphNode{
			ID: gn.ID, Label: gn.Label, Group: gn.Group, Tone: gn.Tone, Subtitle: gn.Subtitle, Weight: w,
		})
	}
	for i, ge := range j.GraphEdges {
		if ge == nil {
			return fmt.Errorf("%s: graph edge %d is null", where(id), i)
		}
		if !nodeIDs[ge.From] {
			return fmt.Errorf("%s: graph edge %d: unknown source node %q", where(id), i, ge.From)
		}
		if !nodeIDs[ge.To] {
			return fmt.Errorf("%s: graph edge %d: unknown target node %q", where(id), i, ge.To)
		}
		if len(ge.Label) > maxGraphLabel || strings.ContainsFunc(ge.Label, Spoofing) {
			return fmt.Errorf("%s: graph edge %d has invalid label", where(id), i)
		}
		if !slices.Contains(Tones, ge.Tone) {
			return fmt.Errorf("%s: graph edge %d: tone %q is not a colour token", where(id), i, ge.Tone)
		}
		r.text += len(ge.From) + len(ge.To) + len(ge.Label)
		n.GraphEdges = append(n.GraphEdges, &GraphEdge{
			From: ge.From, To: ge.To, Label: ge.Label, Tone: ge.Tone, Dashed: ge.Dashed,
		})
	}
	if j.Value != "" && !nodeIDs[j.Value] {
		return fmt.Errorf("%s: graph value %q does not match any node id", where(id), j.Value)
	}
	if r.text > maxTreeText {
		return fmt.Errorf("the tree holds more than %d KiB of text", maxTreeText>>10)
	}
	return nil
}

// badges validates up to limit Badges, counting their text toward r.text.
func (r *treeReader) badges(in []*rawBadge, limit int, loc string) ([]*Badge, error) {
	if len(in) > limit {
		return nil, fmt.Errorf("%s: at most %d badges", loc, limit)
	}
	out := make([]*Badge, 0, len(in))
	for i, b := range in {
		if b == nil {
			return nil, fmt.Errorf("%s: badge %d is null", loc, i)
		}
		if b.Text == "" && b.Icon == "" {
			return nil, fmt.Errorf("%s: badge %d requires text or icon", loc, i)
		}
		if utf8.RuneCountInString(b.Text) > maxBadgeText || strings.ContainsFunc(b.Text, Spoofing) {
			return nil, fmt.Errorf("%s: badge %d text is over %d runes or holds control or reordering characters", loc, i, maxBadgeText)
		}
		if !slices.Contains(Tones, b.Tone) {
			return nil, fmt.Errorf("%s: badge %d: tone %q is not a colour token", loc, i, b.Tone)
		}
		if !slices.Contains(BadgeVariants, b.Variant) {
			return nil, fmt.Errorf("%s: badge %d: variant %q is not soft, solid, outline or mono", loc, i, b.Variant)
		}
		if b.Icon != "" && !r.validIcon(b.Icon) {
			return nil, fmt.Errorf("%s: badge %d: icon %q is not a bundled Lucide icon", loc, i, b.Icon)
		}
		r.text += len(b.Text) + len(b.Icon)
		if r.text > maxTreeText {
			return nil, fmt.Errorf("the tree holds more than %d KiB of text", maxTreeText>>10)
		}
		out = append(out, &Badge{
			Text: b.Text, Tone: b.Tone, Variant: b.Variant, Icon: b.Icon,
		})
	}
	return out, nil
}

// dag validates a dag node's rows into n, and refuses rows on any other node.
func (r *treeReader) dag(j *rawNode, n *Node, id string) error {
	if j.Kind != KindDag {
		if len(j.Rows) > 0 {
			return fmt.Errorf("%s: only a dag has rows", where(id))
		}
		return nil
	}
	if len(j.Rows) > maxDagRows {
		return fmt.Errorf("%s: a dag has at most %d rows", where(id), maxDagRows)
	}
	rowIDs := make(map[string]bool, len(j.Rows))
	for i, row := range j.Rows {
		if row == nil {
			return fmt.Errorf("%s: dag row %d is null", where(id), i)
		}
		if row.ID == "" || utf8.RuneCountInString(row.ID) > maxDagID || len(row.ID) > maxDagID*4 || strings.ContainsFunc(row.ID, Spoofing) {
			return fmt.Errorf("%s: dag row %d has invalid id %q", where(id), i, row.ID)
		}
		if rowIDs[row.ID] {
			return fmt.Errorf("%s: dag row id %q is duplicated", where(id), row.ID)
		}
		rowIDs[row.ID] = true
		if len(row.Parents) > maxDagParents {
			return fmt.Errorf("%s: dag row %q has more than %d parents", where(id), row.ID, maxDagParents)
		}
		for pi, p := range row.Parents {
			if p == "" || utf8.RuneCountInString(p) > maxDagID || len(p) > maxDagID*4 || strings.ContainsFunc(p, Spoofing) {
				return fmt.Errorf("%s: dag row %q parent %d has invalid id %q", where(id), row.ID, pi, p)
			}
			r.text += len(p)
		}
		if utf8.RuneCountInString(row.Text) > maxDagText || strings.ContainsFunc(row.Text, Spoofing) {
			return fmt.Errorf("%s: dag row %q text is over %d characters or holds control or reordering characters", where(id), row.ID, maxDagText)
		}
		if utf8.RuneCountInString(row.Detail) > maxDagDetail || strings.ContainsFunc(row.Detail, Spoofing) {
			return fmt.Errorf("%s: dag row %q detail is over %d characters or holds control or reordering characters", where(id), row.ID, maxDagDetail)
		}
		if utf8.RuneCountInString(row.Meta) > maxDagMeta || strings.ContainsFunc(row.Meta, Spoofing) {
			return fmt.Errorf("%s: dag row %q meta is over %d characters or holds control or reordering characters", where(id), row.ID, maxDagMeta)
		}
		if !slices.Contains(Tones, row.Tone) {
			return fmt.Errorf("%s: dag row %q: tone %q is not a colour token", where(id), row.ID, row.Tone)
		}
		if row.Icon != "" && !r.validIcon(row.Icon) {
			return fmt.Errorf("%s: dag row %q: icon %q is not a bundled Lucide icon", where(id), row.ID, row.Icon)
		}
		var rowBadges []*Badge
		if len(row.Badges) > 0 {
			var err error
			rowBadges, err = r.badges(row.Badges, maxDagRowBadges, fmt.Sprintf("%s dag row %q", where(id), row.ID))
			if err != nil {
				return err
			}
		}
		r.text += len(row.ID) + len(row.Text) + len(row.Detail) + len(row.Meta) + len(row.Icon)
		if r.text > maxTreeText {
			return fmt.Errorf("the tree holds more than %d KiB of text", maxTreeText>>10)
		}
		n.Rows = append(n.Rows, &Row{
			ID: row.ID, Parents: row.Parents, Text: row.Text, Detail: row.Detail, Meta: row.Meta,
			Badges: rowBadges, Tone: row.Tone, Strong: row.Strong, Icon: row.Icon,
		})
	}
	return nil
}

// message reads a node's message: null, or an array of a name and up to
// a few KiB of arguments.
func message(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if len(raw) > maxMessage {
		return nil, fmt.Errorf("over %d KiB", maxMessage>>10)
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil || len(parts) == 0 {
		return nil, fmt.Errorf("a message is [name, ...arguments]")
	}
	var name string
	if err := json.Unmarshal(parts[0], &name); err != nil || !messageName.MatchString(name) {
		return nil, fmt.Errorf("a message's name is a word")
	}
	return raw, nil
}

func finite(v, lo, hi float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi }

// spoofingInline is Spoofing but for a line break or tab, which text may hold.
func spoofingInline(r rune) bool { return r != '\n' && r != '\t' && Spoofing(r) }

// Spoofing says r is a control character or one of Unicode's marks that
// reorder or hide text, which could make a title or a label read as
// something else.
func Spoofing(r rune) bool {
	switch {
	case unicode.IsControl(r):
		return true
	case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069, r == 0x200E, r == 0x200F, r == 0x061C:
		return true
	case r == 0x200B || r == 0x200C || r == 0x200D || r == 0xFEFF:
		return true
	}
	return false
}

// Printable is s with every Spoofing character but a line break and a
// tab written as its escape (\x1b, \u202e), visible and inert; text with
// none is returned as it is.
func Printable(s string) string {
	if !strings.ContainsFunc(s, spoofingInline) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case !spoofingInline(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

func where(id string) string {
	if id == "" {
		return "the root"
	}
	return "node " + id
}
