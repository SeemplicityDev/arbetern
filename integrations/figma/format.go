package figma

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/justmike1/arbetern/internal/text"
)

const (
	maxOutput      = 48 << 10
	maxCharacters  = 300
	maxMessage     = 800
	maxDescription = 160
)

// FormatFile renders a file's pages and the top-level nodes on each.
func FormatFile(key string, f *File) string {
	var rows [][]string
	for _, page := range f.Document.Children {
		shown := 0
		for _, n := range page.Children {
			if hidden(n) {
				continue
			}
			rows = append(rows, []string{page.Name, n.Type, n.Name, n.ID, size(n), devStatus(n)})
			shown++
		}
		if shown == 0 {
			rows = append(rows, []string{page.Name, "", "(empty)"})
		}
	}
	return fmt.Sprintf("File %q (%s), version %s, last modified %s: %s\n", f.Name, f.EditorType, f.Version, f.LastModified, Link(key, "")) +
		text.Table{
			Headers:  []string{"Page", "Type", "Name", "Node", "Size", "Status"},
			Rows:     rows,
			MaxBytes: maxOutput,
			Hint:     "ask figma_get_nodes about the frames of one page",
		}.String()
}

// FormatNodes renders each requested subtree as an indented outline, one node per line.
func FormatNodes(key string, n *Nodes, ids []string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "File %q (%s), last modified %s\n", n.Name, n.EditorType, n.LastModified)
	o := outline{sb: &sb}
	for _, id := range ids {
		entry := n.Nodes[id]
		if entry == nil {
			fmt.Fprintf(&sb, "\nNode %s is not in this file.\n", id)
			continue
		}
		fmt.Fprintf(&sb, "\nNode %s: %s\n", id, Link(key, id))
		o.styles, o.components = entry.Styles, entry.Components
		o.write(entry.Document, 0)
	}
	if o.omitted > 0 {
		fmt.Fprintf(&sb, "\n%d more nodes are not shown. Ask about a child's node id, or pass a smaller depth.\n", o.omitted)
	}
	return sb.String()
}

type outline struct {
	sb         *strings.Builder
	styles     map[string]Style
	components map[string]Component
	omitted    int
}

func (o *outline) write(n Node, depth int) {
	if hidden(n) {
		return
	}
	if o.sb.Len() >= maxOutput {
		o.omitted += countVisible(n)
		return
	}
	o.sb.WriteString(strings.Repeat("  ", depth))
	o.sb.WriteString(o.describe(n))
	o.sb.WriteByte('\n')
	for _, c := range n.Children {
		o.write(c, depth+1)
	}
}

func (o *outline) describe(n Node) string {
	parts := []string{fmt.Sprintf("%s %q [%s]", n.Type, n.Name, n.ID)}
	add := func(s string) {
		if s != "" {
			parts = append(parts, s)
		}
	}
	add(size(n))
	if n.Characters != "" {
		add(strconv.Quote(text.Truncate(n.Characters, maxCharacters)))
	}
	add(typeStyle(n.Style))
	add(layout(n))
	add(paints("fill", n.Fills, 0))
	add(paints("stroke", n.Strokes, n.StrokeWeight))
	add(radius(n))
	if n.Opacity != nil && *n.Opacity < 1 {
		add("opacity " + percent(*n.Opacity))
	}
	if c, ok := o.components[n.ComponentID]; ok {
		add(fmt.Sprintf("instance of %q", c.Name))
	}
	add(properties(n.ComponentProperties))
	add(o.styleNames(n.Styles))
	add(devStatus(n))
	return strings.Join(parts, " · ")
}

func (o *outline) styleNames(applied map[string]string) string {
	var names []string
	for kind, id := range applied {
		if s, ok := o.styles[id]; ok {
			names = append(names, fmt.Sprintf("%s style %q", kind, s.Name))
		}
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func countVisible(n Node) int {
	if hidden(n) {
		return 0
	}
	total := 1
	for _, c := range n.Children {
		total += countVisible(c)
	}
	return total
}

func hidden(n Node) bool { return n.Visible != nil && !*n.Visible }

func size(n Node) string {
	if n.Bounds == nil {
		return ""
	}
	return num(n.Bounds.Width) + "×" + num(n.Bounds.Height)
}

func typeStyle(s *TypeStyle) string {
	if s == nil || s.FontFamily == "" {
		return ""
	}
	out := s.FontFamily + " " + num(s.FontSize)
	if s.LineHeightPx > 0 {
		out += "/" + num(s.LineHeightPx)
	}
	if s.FontWeight > 0 {
		out += " w" + num(s.FontWeight)
	}
	if s.Italic {
		out += " italic"
	}
	if s.LetterSpacing != 0 {
		out += " tracking " + num(s.LetterSpacing)
	}
	if s.TextCase != "" && s.TextCase != "ORIGINAL" {
		out += " " + words(s.TextCase)
	}
	if s.TextAlignHorizontal != "" && s.TextAlignHorizontal != "LEFT" {
		out += " align " + words(s.TextAlignHorizontal)
	}
	return out
}

func layout(n Node) string {
	var parts []string
	switch n.LayoutMode {
	case "HORIZONTAL":
		parts = append(parts, "row")
	case "VERTICAL":
		parts = append(parts, "column")
	case "GRID":
		parts = append(parts, "grid")
	}
	if len(parts) > 0 {
		if n.ItemSpacing != 0 {
			parts = append(parts, "gap "+num(n.ItemSpacing))
		}
		if p := padding(n); p != "" {
			parts = append(parts, "padding "+p)
		}
		if a := n.PrimaryAxisAlignItems; a != "" && a != "MIN" {
			parts = append(parts, "main "+words(a))
		}
		if a := n.CounterAxisAlignItems; a != "" && a != "MIN" {
			parts = append(parts, "cross "+words(a))
		}
		if n.LayoutWrap == "WRAP" {
			parts = append(parts, "wrap")
		}
	}
	h, v := n.SizingHorizontal, n.SizingVertical
	if (h != "" && h != "FIXED") || (v != "" && v != "FIXED") {
		parts = append(parts, "width "+words(text.FirstNonBlank(h, "FIXED"))+", height "+words(text.FirstNonBlank(v, "FIXED")))
	}
	return strings.Join(parts, " ")
}

func padding(n Node) string {
	t, r, b, l := n.PaddingTop, n.PaddingRight, n.PaddingBottom, n.PaddingLeft
	switch {
	case t == 0 && r == 0 && b == 0 && l == 0:
		return ""
	case t == r && r == b && b == l:
		return num(t)
	case t == b && r == l:
		return num(t) + " " + num(r)
	}
	return num(t) + " " + num(r) + " " + num(b) + " " + num(l)
}

func paints(kind string, list []Paint, weight float64) string {
	var shown []string
	for _, p := range list {
		if p.Visible == nil || *p.Visible {
			shown = append(shown, paint(p))
		}
	}
	if len(shown) == 0 {
		return ""
	}
	out := kind + " " + strings.Join(shown, ", ")
	if weight > 0 {
		out += " " + num(weight) + "px"
	}
	return out
}

func paint(p Paint) string {
	switch {
	case p.Type == "SOLID" && p.Color != nil:
		out := fmt.Sprintf("#%02X%02X%02X", channel(p.Color.R), channel(p.Color.G), channel(p.Color.B))
		alpha := p.Color.A
		if p.Opacity != nil {
			alpha *= *p.Opacity
		}
		if alpha < 1 {
			out += " " + percent(alpha)
		}
		return out
	case strings.HasPrefix(p.Type, "GRADIENT_"):
		return "gradient"
	}
	return words(p.Type)
}

func radius(n Node) string {
	if r := n.CornerRadii; len(r) == 4 && (r[0] != r[1] || r[1] != r[2] || r[2] != r[3]) {
		return "radius " + num(r[0]) + "/" + num(r[1]) + "/" + num(r[2]) + "/" + num(r[3])
	}
	if n.CornerRadius > 0 {
		return "radius " + num(n.CornerRadius)
	}
	return ""
}

func properties(props map[string]ComponentProperty) string {
	pairs := make([]string, 0, len(props))
	for name, p := range props {
		if i := strings.LastIndex(name, "#"); i > 0 {
			name = name[:i]
		}
		pairs = append(pairs, fmt.Sprintf("%s=%v", name, p.Value))
	}
	sort.Strings(pairs)
	return strings.Join(pairs, ", ")
}

func devStatus(n Node) string {
	if n.DevStatus == nil || n.DevStatus.Type == "" || n.DevStatus.Type == "NONE" {
		return ""
	}
	return words(n.DevStatus.Type)
}

func num(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

func percent(v float64) string {
	return strconv.Itoa(int(math.Round(v*100))) + "%"
}

func channel(v float64) int {
	return int(math.Round(math.Max(0, math.Min(1, v)) * 255))
}

func words(enum string) string {
	return strings.ToLower(strings.ReplaceAll(enum, "_", " "))
}

// FormatImages lists the rendered image of each node.
func FormatImages(ids []string, urls map[string]string) string {
	var sb strings.Builder
	for _, id := range ids {
		if u := urls[id]; u != "" {
			fmt.Fprintf(&sb, "%s: %s\n", id, u)
		} else {
			fmt.Fprintf(&sb, "%s: nothing was rendered (the node is empty or invisible)\n", id)
		}
	}
	sb.WriteString("Figma keeps these image links for up to 30 days.\n")
	return sb.String()
}

// FormatComments renders comment threads newest first, each with its replies, up to limit threads.
func FormatComments(all []Comment, openOnly bool, limit int) string {
	replies := map[string][]Comment{}
	var threads []Comment
	total, open := 0, 0
	for _, c := range all {
		if c.ParentID != "" {
			replies[c.ParentID] = append(replies[c.ParentID], c)
			continue
		}
		total++
		if c.ResolvedAt == "" {
			open++
		} else if openOnly {
			continue
		}
		threads = append(threads, c)
	}
	sort.Slice(threads, func(i, j int) bool { return threads[i].CreatedAt > threads[j].CreatedAt })

	var sb strings.Builder
	fmt.Fprintf(&sb, "%d comment threads, %d of them open.\n", total, open)
	shown := 0
	for _, t := range threads {
		if shown == limit || sb.Len() >= maxOutput {
			break
		}
		shown++
		state := "open"
		if t.ResolvedAt != "" {
			state = "resolved"
		}
		sb.WriteString("\n")
		if t.OrderID != "" {
			sb.WriteString("#" + t.OrderID + " ")
		}
		fmt.Fprintf(&sb, "%s · %s · %s", state, t.User.Handle, t.CreatedAt)
		if t.ClientMeta != nil && t.ClientMeta.NodeID != "" {
			sb.WriteString(" · on node " + t.ClientMeta.NodeID)
		}
		sb.WriteString("\n" + indent(text.Truncate(t.Message, maxMessage), "  ") + "\n")
		thread := replies[t.ID]
		sort.Slice(thread, func(i, j int) bool { return thread[i].CreatedAt < thread[j].CreatedAt })
		for _, r := range thread {
			fmt.Fprintf(&sb, "  ↳ %s · %s\n%s\n", r.User.Handle, r.CreatedAt, indent(text.Truncate(r.Message, maxMessage), "    "))
		}
	}
	if rest := len(threads) - shown; rest > 0 {
		fmt.Fprintf(&sb, "\n%d more threads are not shown; pass a higher limit to see them.\n", rest)
	}
	return sb.String()
}

func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

// FormatLibrary lists the published components and styles whose names contain query.
func FormatLibrary(comps []PublishedComponent, styles []PublishedStyle, query string) string {
	q := strings.ToLower(strings.TrimSpace(query))
	match := func(name string) bool { return q == "" || strings.Contains(strings.ToLower(name), q) }

	var compRows, styleRows [][]string
	for _, c := range comps {
		if !match(c.Name) {
			continue
		}
		var where []string
		if f := c.ContainingFrame; f != nil {
			for _, part := range []string{f.PageName, f.Name} {
				if part != "" {
					where = append(where, part)
				}
			}
		}
		compRows = append(compRows, []string{c.Name, c.NodeID, strings.Join(where, " / "), text.Truncate(c.Description, maxDescription)})
	}
	for _, s := range styles {
		if match(s.Name) {
			styleRows = append(styleRows, []string{words(s.StyleType), s.Name, s.NodeID, text.Truncate(s.Description, maxDescription)})
		}
	}
	sort.Slice(compRows, func(i, j int) bool { return compRows[i][0] < compRows[j][0] })
	sort.Slice(styleRows, func(i, j int) bool {
		return styleRows[i][0]+styleRows[i][1] < styleRows[j][0]+styleRows[j][1]
	})

	var sb strings.Builder
	fmt.Fprintf(&sb, "%d published components and %d published styles", len(compRows), len(styleRows))
	if q != "" {
		fmt.Fprintf(&sb, " match %q", strings.TrimSpace(query))
	}
	sb.WriteString(".\n")
	if len(comps) == 0 && len(styles) == 0 {
		sb.WriteString("The file publishes nothing to a team library; figma_get_nodes shows the components drawn in it.\n")
	}
	const hint = "pass query to narrow by name"
	if len(compRows) > 0 {
		sb.WriteString("\nComponents\n" + text.Table{Headers: []string{"Name", "Node", "Page / frame", "Description"}, Rows: compRows, MaxBytes: maxOutput / 2, Hint: hint}.String())
	}
	if len(styleRows) > 0 {
		sb.WriteString("\nStyles\n" + text.Table{Headers: []string{"Type", "Name", "Node", "Description"}, Rows: styleRows, MaxBytes: maxOutput / 2, Hint: hint}.String())
	}
	return sb.String()
}

// FormatFolders lists folders under the kind ("Team" or "Folder") and name of what holds them.
func FormatFolders(kind string, l *FolderList) string {
	if len(l.Folders) == 0 {
		return fmt.Sprintf("%s %q has no folders the token's owner can see.\n", kind, l.Name)
	}
	rows := make([][]string, 0, len(l.Folders))
	for _, f := range l.Folders {
		rows = append(rows, []string{f.Name, f.ID})
	}
	sort.Slice(rows, func(i, j int) bool { return strings.ToLower(rows[i][0]) < strings.ToLower(rows[j][0]) })
	return fmt.Sprintf("%s %q has %d folders.\n", kind, l.Name, len(rows)) +
		text.Table{Headers: []string{"Folder", "ID"}, Rows: rows}.String()
}

// FormatFolderFiles lists a folder's files, most recently changed first.
func FormatFolderFiles(f *FolderFiles) string {
	if len(f.Files) == 0 {
		return fmt.Sprintf("Folder %q has no files the token's owner can see.\n", f.Name)
	}
	sort.Slice(f.Files, func(i, j int) bool { return f.Files[i].LastModified > f.Files[j].LastModified })
	rows := make([][]string, 0, len(f.Files))
	for _, file := range f.Files {
		rows = append(rows, []string{file.Name, file.Key, file.LastModified, Link(file.Key, "")})
	}
	return fmt.Sprintf("Folder %q has %d files.\n", f.Name, len(rows)) +
		text.Table{Headers: []string{"File", "Key", "Last modified", "Link"}, Rows: rows}.String()
}
