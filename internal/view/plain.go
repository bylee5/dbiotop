package view

import (
	"strings"

	"github.com/mattn/go-runewidth"
)

// ColumnWidths lays out a table for a screen width: fixed columns get
// max(width, title), Flex columns share what is left (at least 10).
func ColumnWidths(t *Table, w int) []int {
	ws := make([]int, len(t.Columns))
	used, flex := 0, -1
	for i, c := range t.Columns {
		if c.Flex {
			flex = i
			continue
		}
		ws[i] = max(c.Width, runewidth.StringWidth(c.Title))
		used += ws[i] + 1
	}
	if flex >= 0 {
		ws[flex] = max(w-used, 10)
	}
	return ws
}

// FitCell pads or truncates s to width display columns.
func FitCell(s string, width int, right bool) string {
	if runewidth.StringWidth(s) > width {
		s = runewidth.Truncate(s, width, "~")
	}
	pad := width - runewidth.StringWidth(s)
	if right {
		return strings.Repeat(" ", pad) + s
	}
	return s + strings.Repeat(" ", pad)
}

// PlainText renders the whole screen without colours, maxRows rows of the
// main table at most (0 = all). Used by --snapshot.
func (s *Screen) PlainText(width, maxRows int) string {
	var b strings.Builder
	line := func(t string) {
		b.WriteString(strings.TrimRight(runewidth.Truncate(t, width, ""), " "))
		b.WriteByte('\n')
	}
	table := func(t *Table, limit int) {
		ws := ColumnWidths(t, width)
		var h []string
		for i, c := range t.Columns {
			h = append(h, FitCell(c.Title, ws[i], c.Right))
		}
		line(strings.Join(h, " "))
		for n, r := range t.Rows {
			if limit > 0 && n >= limit {
				line("...")
				break
			}
			var cells []string
			for i, c := range r.Cells {
				cells = append(cells, FitCell(c.Text, ws[i], t.Columns[i].Right))
			}
			line(strings.Join(cells, " "))
		}
	}
	for _, l := range s.Header {
		line(l.Text())
	}
	for _, t := range s.Fixed {
		line("")
		table(t, 0)
	}
	if len(s.Notes) > 0 {
		line("")
		for _, l := range s.Notes {
			line(l.Text())
		}
	}
	if s.Main != nil {
		line("")
		table(s.Main, maxRows)
	}
	return b.String()
}
