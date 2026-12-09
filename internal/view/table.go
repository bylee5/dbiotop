package view

import (
	"sort"
	"strings"
)

// Column describes a table column.
type Column struct {
	Title string
	Width int
	Right bool
	Flex  bool // takes the remaining width (last text column)
	Text  bool // sort as text instead of by Num
}

// Cell is one table cell; Num is the sort key for numeric columns.
type Cell struct {
	Text  string
	Num   float64
	Style Style
}

// Row is one table row.
type Row struct {
	Cells []Cell
	Style Style // applied to cells whose own style is Normal
}

// Table is a titled, sortable table.
type Table struct {
	Title   string
	Columns []Column
	Rows    []Row
	SortCol int  // -1: keep insertion order
	Asc     bool // ascending instead of the default descending
}

// SortState is the user's choice for one mode.
type SortState struct {
	Col int
	Asc bool
	Set bool
}

// apply filters (case-insensitive substring of any cell) and sorts.
func (t *Table) apply(filter string, st SortState) {
	if st.Set && st.Col >= 0 && st.Col < len(t.Columns) {
		t.SortCol, t.Asc = st.Col, st.Asc
	}
	if f := strings.ToLower(strings.TrimSpace(filter)); f != "" {
		kept := t.Rows[:0]
		for _, r := range t.Rows {
			for _, c := range r.Cells {
				if strings.Contains(strings.ToLower(c.Text), f) {
					kept = append(kept, r)
					break
				}
			}
		}
		t.Rows = kept
	}
	if t.SortCol < 0 || t.SortCol >= len(t.Columns) {
		return
	}
	col, asc, text := t.SortCol, t.Asc, t.Columns[t.SortCol].Text
	sort.SliceStable(t.Rows, func(i, j int) bool {
		a, b := t.Rows[i].Cells[col], t.Rows[j].Cells[col]
		if text {
			if asc {
				return a.Text < b.Text
			}
			return a.Text > b.Text
		}
		if asc {
			return a.Num < b.Num
		}
		return a.Num > b.Num
	})
}

// TSV renders the header and rows as tab-separated text, with prefix
// columns (e.g. a timestamp) in front of every line.
func (t *Table) TSV(prefixHead []string, prefix []string, header bool) string {
	var b strings.Builder
	if header {
		h := append([]string{}, prefixHead...)
		for _, c := range t.Columns {
			h = append(h, c.Title)
		}
		b.WriteString(strings.Join(h, "\t"))
		b.WriteByte('\n')
	}
	for _, r := range t.Rows {
		f := append([]string{}, prefix...)
		for _, c := range r.Cells {
			f = append(f, strings.ReplaceAll(c.Text, "\t", " "))
		}
		b.WriteString(strings.Join(f, "\t"))
		b.WriteByte('\n')
	}
	return b.String()
}
