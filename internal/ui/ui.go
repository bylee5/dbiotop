// Package ui draws view screens with tcell and handles keys.
package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/bylee5/dbiotop/internal/model"
	"github.com/bylee5/dbiotop/internal/view"
)

// Controller is the part of the sampling loop the UI drives.
type Controller interface {
	Interval() time.Duration
	SetInterval(time.Duration)
	SetPaused(bool)
	RefreshNow()
	Frames() <-chan *model.Frame
}

type prompt struct {
	label string
	buf   []rune
	done  func(string)
}

// UI is the interactive terminal front end.
type UI struct {
	scr    tcell.Screen
	ctl    Controller
	st     *view.State
	frame  *model.Frame
	screen *view.Screen
	scroll map[view.Mode]int
	help   bool
	prompt *prompt
	msg    string
	msgAt  time.Time
	mainH  int // rows available to the main table at last draw
}

// Run starts the UI and blocks until the user quits or ctx ends.
func Run(ctx context.Context, ctl Controller, st *view.State) error {
	scr, err := tcell.NewScreen()
	if err != nil {
		return err
	}
	if err := scr.Init(); err != nil {
		return err
	}
	defer scr.Fini()
	u := &UI{scr: scr, ctl: ctl, st: st, scroll: map[view.Mode]int{}}

	events := make(chan tcell.Event, 16)
	quit := make(chan struct{})
	go scr.ChannelEvents(events, quit)
	defer close(quit)

	u.draw()
	for {
		select {
		case <-ctx.Done():
			return nil
		case f := <-ctl.Frames():
			if !u.st.Paused {
				u.frame = f
			}
			u.draw()
		case ev := <-events:
			switch e := ev.(type) {
			case *tcell.EventResize:
				scr.Sync()
			case *tcell.EventKey:
				if u.key(e) {
					return nil
				}
			}
			u.draw()
		}
	}
}

// key handles one key press; it returns true to quit.
func (u *UI) key(e *tcell.EventKey) bool {
	if u.prompt != nil {
		return u.promptKey(e)
	}
	if u.help {
		u.help = false
		return e.Key() == tcell.KeyCtrlC
	}
	page := u.mainH - 1
	if page < 1 {
		page = 1
	}
	switch e.Key() {
	case tcell.KeyCtrlC, tcell.KeyEscape:
		return e.Key() == tcell.KeyCtrlC
	case tcell.KeyUp:
		u.scrollBy(-1)
	case tcell.KeyDown:
		u.scrollBy(1)
	case tcell.KeyPgUp:
		u.scrollBy(-page)
	case tcell.KeyPgDn:
		u.scrollBy(page)
	case tcell.KeyHome:
		u.scroll[u.st.Mode] = 0
	case tcell.KeyEnd:
		u.scrollBy(1 << 30)
	case tcell.KeyTab:
		u.cycleMode()
	case tcell.KeyRune:
		return u.runeKey(e.Rune())
	}
	return false
}

func (u *UI) runeKey(r rune) bool {
	if r >= '1' && r <= '6' {
		u.setMode(view.Modes[r-'1'])
		return false
	}
	for _, m := range view.Modes {
		if r == rune(m) {
			u.setMode(m)
			return false
		}
	}
	switch r {
	case 'q':
		return true
	case '?', 'h':
		u.help = true
	case 'j':
		u.scrollBy(1)
	case 'k':
		u.scrollBy(-1)
	case '<', ',':
		u.moveSort(-1)
	case '>', '.':
		u.moveSort(1)
	case 'r':
		s := u.sortState()
		s.Asc = !s.Asc
		u.st.Sort[u.st.Mode] = s
	case '/', 'f':
		u.prompt = &prompt{label: "filter: ", buf: []rune(u.st.Filter), done: func(s string) {
			u.st.Filter = s
			u.scroll[u.st.Mode] = 0
		}}
	case 'c':
		u.st.Filter = ""
	case 'i':
		u.st.ShowIdle = !u.st.ShowIdle
		u.flash("idle rows " + onOff(u.st.ShowIdle))
	case 'a':
		u.st.ShowParts = !u.st.ShowParts
		u.flash("partitions " + onOff(u.st.ShowParts))
	case 's':
		cur := strconv.FormatFloat(u.ctl.Interval().Seconds(), 'f', -1, 64)
		u.prompt = &prompt{label: "interval seconds: ", buf: []rune(cur), done: func(s string) {
			v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil || v <= 0 {
				u.flash("bad interval")
				return
			}
			u.ctl.SetInterval(time.Duration(v * float64(time.Second)))
			u.flash("interval " + u.ctl.Interval().String())
		}}
	case 'p':
		u.st.Paused = !u.st.Paused
		u.ctl.SetPaused(u.st.Paused)
	case ' ':
		u.ctl.RefreshNow()
	}
	return false
}

func (u *UI) promptKey(e *tcell.EventKey) bool {
	p := u.prompt
	switch e.Key() {
	case tcell.KeyEnter:
		u.prompt = nil
		p.done(string(p.buf))
	case tcell.KeyEscape:
		u.prompt = nil
	case tcell.KeyCtrlC:
		return true
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if len(p.buf) > 0 {
			p.buf = p.buf[:len(p.buf)-1]
		}
	case tcell.KeyCtrlU:
		p.buf = p.buf[:0]
	case tcell.KeyRune:
		p.buf = append(p.buf, e.Rune())
	}
	return false
}

func onOff(b bool) string {
	if b {
		return "shown"
	}
	return "hidden"
}

func (u *UI) flash(s string) { u.msg, u.msgAt = s, time.Now() }

func (u *UI) setMode(m view.Mode) {
	u.st.Mode = m
}

func (u *UI) cycleMode() {
	for i, m := range view.Modes {
		if m == u.st.Mode {
			u.setMode(view.Modes[(i+1)%len(view.Modes)])
			return
		}
	}
}

func (u *UI) scrollBy(n int) {
	v := u.scroll[u.st.Mode] + n
	max := 0
	if u.screen != nil && u.screen.Main != nil {
		max = len(u.screen.Main.Rows) - u.mainH + 1
	}
	if v > max {
		v = max
	}
	if v < 0 {
		v = 0
	}
	u.scroll[u.st.Mode] = v
}

func (u *UI) sortState() view.SortState {
	s, ok := u.st.Sort[u.st.Mode]
	if !ok || !s.Set {
		s = view.SortState{Set: true, Col: 0}
		if u.screen != nil && u.screen.Main != nil {
			s.Col, s.Asc = u.screen.Main.SortCol, u.screen.Main.Asc
		}
	}
	return s
}

func (u *UI) moveSort(d int) {
	if u.screen == nil || u.screen.Main == nil || len(u.screen.Main.Columns) == 0 {
		return
	}
	s := u.sortState()
	n := len(u.screen.Main.Columns)
	s.Col = ((s.Col+d)%n + n) % n
	s.Asc = u.screen.Main.Columns[s.Col].Text // text sorts A→Z, numbers high→low
	u.st.Sort[u.st.Mode] = s
	u.flash("sort: " + u.screen.Main.Columns[s.Col].Title)
}

// ---- drawing ----

var styles = map[view.Style]tcell.Style{
	view.Normal: tcell.StyleDefault,
	view.Bold:   tcell.StyleDefault.Bold(true),
	view.Dim:    tcell.StyleDefault.Foreground(tcell.ColorGray),
	view.Good:   tcell.StyleDefault.Foreground(tcell.ColorGreen),
	view.Warn:   tcell.StyleDefault.Foreground(tcell.ColorYellow).Bold(true),
	view.Crit:   tcell.StyleDefault.Foreground(tcell.ColorWhite).Background(tcell.ColorRed).Bold(true),
	view.Title:  tcell.StyleDefault.Foreground(tcell.ColorAqua).Bold(true),
	view.Head:   tcell.StyleDefault.Reverse(true),
}

func (u *UI) draw() {
	u.scr.Clear()
	w, h := u.scr.Size()
	if u.help {
		for y, l := range view.HelpLines() {
			if y >= h {
				break
			}
			u.drawLine(0, y, w, l)
		}
		u.scr.Show()
		return
	}
	s := view.Build(u.frame, u.st)
	u.screen = s
	y := 0
	for _, l := range s.Header {
		if y >= h-1 {
			break
		}
		u.drawLine(0, y, w, l)
		y++
	}
	for _, t := range s.Fixed {
		if y >= h-3 {
			break
		}
		y++
		y = u.drawTable(t, y, h-1-y, 0, w, false)
	}
	if len(s.Notes) > 0 {
		y++
		for _, l := range s.Notes {
			if y >= h-3 {
				break
			}
			u.drawLine(0, y, w, l)
			y++
		}
	}
	if s.Main != nil && y < h-2 {
		y++
		u.mainH = h - 1 - y - 1 // minus table header and footer
		u.scrollBy(0)           // clamp after the row count changed
		u.drawTable(s.Main, y, h-1-y, u.scroll[u.st.Mode], w, true)
	}
	u.drawFooter(w, h)
	u.scr.Show()
}

func (u *UI) drawTable(t *view.Table, y, maxRows, offset, w int, main bool) int {
	if maxRows <= 0 {
		return y
	}
	ws := view.ColumnWidths(t, w)
	// Header row, sorted column highlighted.
	x := 0
	hs := styles[view.Head]
	u.fill(0, y, w, ' ', hs)
	for i, c := range t.Columns {
		st := hs
		title := c.Title
		if main && i == t.SortCol {
			st = hs.Foreground(tcell.ColorYellow).Bold(true)
			if t.Asc {
				title += "↑"
			} else {
				title += "↓"
			}
		}
		u.drawCell(x, y, ws[i], title, c.Right, st)
		x += ws[i] + 1
	}
	y++
	rows := t.Rows
	if offset > 0 && offset < len(rows) {
		rows = rows[offset:]
	} else if offset >= len(rows) {
		rows = nil
	}
	for _, r := range rows {
		if maxRows-1 <= 0 {
			break
		}
		x = 0
		for i, c := range r.Cells {
			if i >= len(ws) {
				break
			}
			st := c.Style
			if st == view.Normal {
				st = r.Style
			}
			u.drawCell(x, y, ws[i], c.Text, t.Columns[i].Right, styles[st])
			x += ws[i] + 1
		}
		y++
		maxRows--
	}
	return y
}

func (u *UI) drawCell(x, y, width int, s string, right bool, st tcell.Style) {
	sw := runewidth.StringWidth(s)
	if sw > width {
		s = runewidth.Truncate(s, width, "~")
		sw = runewidth.StringWidth(s)
	}
	if right {
		x += width - sw
	}
	u.text(x, y, x+width, s, st)
}

func (u *UI) drawLine(x, y, w int, l view.Line) {
	for _, s := range l {
		x = u.text(x, y, w, s.Text, styles[s.Style])
		if x >= w {
			return
		}
	}
}

// text draws s from x, clipping at maxX, and returns the next x.
func (u *UI) text(x, y, maxX int, s string, st tcell.Style) int {
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if rw == 0 {
			continue
		}
		if x+rw > maxX {
			return maxX
		}
		u.scr.SetContent(x, y, r, nil, st)
		x += rw
	}
	return x
}

func (u *UI) fill(x, y, w int, r rune, st tcell.Style) {
	for i := x; i < w; i++ {
		u.scr.SetContent(i, y, r, nil, st)
	}
}

func (u *UI) drawFooter(w, h int) {
	y := h - 1
	st := styles[view.Head]
	u.fill(0, y, w, ' ', st)
	if p := u.prompt; p != nil {
		x := u.text(0, y, w, p.label+string(p.buf), st)
		u.scr.ShowCursor(x, y)
		return
	}
	u.scr.HideCursor()
	left := "O D P T M C:mode  </>:sort r:rev  /:filter i:idle s:interval p:pause ?:help q:quit"
	if u.msg != "" && time.Since(u.msgAt) < 3*time.Second {
		left = u.msg
	}
	u.text(0, y, w, left, st)
	if s := u.screen; s != nil && s.Main != nil {
		n := len(s.Main.Rows)
		first := u.scroll[u.st.Mode] + 1
		last := min(first+u.mainH-1, n)
		if n == 0 {
			first = 0
		}
		right := fmt.Sprintf(" rows %d-%d/%d ", first, last, n)
		u.text(w-runewidth.StringWidth(right), y, w, right, st)
	}
}
