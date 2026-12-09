package view

import (
	"fmt"

	"github.com/bylee5/dbiotop/internal/model"
	"strconv"
	"strings"
)

// Style is a semantic text style; the UI maps it to colours.
type Style int

const (
	Normal Style = iota
	Bold
	Dim
	Good
	Warn
	Crit
	Title
	Head
)

// Seg is a run of text in one style.
type Seg struct {
	Text  string
	Style Style
}

// Line is one screen row.
type Line []Seg

// Text joins the segments.
func (l Line) Text() string {
	var b strings.Builder
	for _, s := range l {
		b.WriteString(s.Text)
	}
	return b.String()
}

func seg(s Style, format string, a ...any) Seg { return Seg{fmt.Sprintf(format, a...), s} }

// Bytes formats a byte count with binary units: 0, 512, 1.5K, 118.2M.
func Bytes(b float64) string {
	if b < 0.5 {
		return "0"
	}
	units := []string{"", "K", "M", "G", "T", "P"}
	i := 0
	for b >= 1024 && i < len(units)-1 {
		b /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatFloat(b, 'f', 0, 64)
	}
	return strconv.FormatFloat(b, 'f', 1, 64) + units[i]
}

// Num formats a rate with dec decimals, compacting large values.
func Num(v float64, dec int) string {
	switch {
	case v >= 1e7:
		return strconv.FormatFloat(v/1e6, 'f', 1, 64) + "M"
	case v >= 1e5:
		return strconv.FormatFloat(v/1e3, 'f', 0, 64) + "k"
	case v >= 1000:
		dec = 0
	}
	return strconv.FormatFloat(v, 'f', dec, 64)
}

// pctStyle colours a limit utilisation percentage.
func pctStyle(p float64) Style {
	switch {
	case p < 0:
		return Dim
	case p >= 95:
		return Crit
	case p >= 80:
		return Warn
	}
	return Normal
}

func pctCell(p float64) Cell {
	if p < 0 {
		return Cell{Text: "-", Num: -1, Style: Dim}
	}
	return Cell{Text: strconv.FormatFloat(p, 'f', 0, 64) + "%", Num: p, Style: pctStyle(p)}
}

func awaitCell(ms float64) Cell {
	st := Normal
	switch {
	case ms >= 50:
		st = Crit
	case ms >= 10:
		st = Warn
	}
	return Cell{Text: strconv.FormatFloat(ms, 'f', 2, 64), Num: ms, Style: st}
}

func numCell(v float64, dec int) Cell {
	st := Normal
	if v == 0 {
		st = Dim
	}
	return Cell{Text: Num(v, dec), Num: v, Style: st}
}

func bytesCell(v float64, ok bool) Cell {
	if !ok {
		return Cell{Text: "?", Num: -1, Style: Dim}
	}
	st := Normal
	if v == 0 {
		st = Dim
	}
	return Cell{Text: Bytes(v), Num: v, Style: st}
}

func textCell(s string) Cell { return Cell{Text: s} }

func stateCell(s model.TaskState) Cell {
	c := Cell{Text: string(rune(s))}
	if s == 'D' {
		c.Style = Warn
	}
	return c
}
