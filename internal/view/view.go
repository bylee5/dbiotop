// Package view turns a model.Frame into terminal-independent lines and
// tables. The TUI draws them; batch mode prints them as TSV.
package view

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bylee5/dbiotop/internal/advice"
	"github.com/bylee5/dbiotop/internal/model"
	"github.com/bylee5/dbiotop/internal/mysqlmon"
)

// Mode selects the screen.
type Mode byte

const (
	Overview  Mode = 'O'
	Devices   Mode = 'D'
	Processes Mode = 'P'
	Threads   Mode = 'T'
	MySQL     Mode = 'M'
	CPUs      Mode = 'C'
)

// Modes lists every mode in key order.
var Modes = []Mode{Overview, Devices, Processes, Threads, MySQL, CPUs}

// Name is the label shown in the header.
func (m Mode) Name() string {
	switch m {
	case Overview:
		return "overview"
	case Devices:
		return "devices"
	case Processes:
		return "processes"
	case Threads:
		return "mysqld threads"
	case MySQL:
		return "mysql"
	case CPUs:
		return "cpu"
	}
	return "?"
}

// ParseMode accepts a mode letter or name.
func ParseMode(s string) (Mode, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, m := range Modes {
		if s == strings.ToLower(string(rune(m))) || s == m.Name() {
			return m, true
		}
	}
	for _, m := range Modes {
		if len(s) > 2 && strings.HasPrefix(m.Name(), s) {
			return m, true
		}
	}
	return 0, false
}

// State is the user-controlled part of rendering.
type State struct {
	Mode      Mode
	Sort      map[Mode]SortState
	Filter    string
	ShowIdle  bool // show processes / threads / devices without I/O
	ShowParts bool // show partitions in the device view
	Paused    bool
	MaxHints  int // hint lines in the header outside the mysql view
}

// NewState returns defaults.
func NewState(m Mode) *State {
	return &State{Mode: m, Sort: map[Mode]SortState{}, MaxHints: 3}
}

// Screen is a rendered frame.
type Screen struct {
	Header []Line
	Fixed  []*Table // drawn in full, above Notes
	Notes  []Line
	Main   *Table // scrollable, sortable
}

// Build renders f for the current state.
func Build(f *model.Frame, st *State) *Screen {
	s := &Screen{}
	if f == nil {
		s.Header = []Line{{seg(Title, "dbiotop"), seg(Dim, "  collecting first sample...")}}
		return s
	}
	hints := advice.Evaluate(f)
	s.Header = header(f, st)
	if st.Mode != MySQL {
		n := st.MaxHints
		for _, h := range hints {
			if n <= 0 {
				break
			}
			if h.Level == advice.Info && st.Mode != Overview {
				continue
			}
			s.Header = append(s.Header, hintLine(h))
			n--
		}
	}

	switch st.Mode {
	case Overview:
		dt := DeviceTable(f, st, false)
		dt.apply("", SortState{})
		s.Fixed = []*Table{dt}
		s.Main = ProcessTable(f, st, false)
	case Devices:
		s.Main = DeviceTable(f, st, true)
	case Processes:
		s.Main = ProcessTable(f, st, true)
	case Threads:
		s.Main = ThreadTable(f, st)
		if len(f.Threads) == 0 {
			s.Notes = []Line{{seg(Dim, "mysqld/mariadbd process not found")}}
		}
	case MySQL:
		s.Notes = mysqlNotes(f, hints)
		s.Main = ConnTable(f, st)
	case CPUs:
		s.Main = CPUTable(f)
	}
	if s.Main != nil {
		s.Main.apply(st.Filter, st.Sort[st.Mode])
	}
	return s
}

func header(f *model.Frame, st *State) []Line {
	l1 := Line{seg(Title, "dbiotop"), seg(Bold, "  %s", f.Host), seg(Normal, "  %s", f.At.Format("15:04:05"))}
	if f.Interval > 0 {
		l1 = append(l1, seg(Dim, "  Δ%.1fs", f.Interval))
	}
	l1 = append(l1, seg(Normal, "  [%c] %s", st.Mode, st.Mode.Name()))
	if st.Paused {
		l1 = append(l1, seg(Warn, "  PAUSED"))
	}
	if st.Filter != "" {
		l1 = append(l1, seg(Warn, "  filter=%q", st.Filter))
	}
	l1 = append(l1, seg(Dim, "   ?:help q:quit"))

	c := f.CPU
	l2 := Line{
		seg(Bold, "CPU "), seg(Normal, "usr %5.1f  sys %5.1f  ", c.User, c.Sys),
		seg(levelStyle(c.IOWait, 20, 40), "iowait %5.1f", c.IOWait),
		seg(levelStyle(c.Steal, 5, 10), "  steal %4.1f", c.Steal),
		seg(Normal, "  idle %5.1f", c.Idle),
		seg(Dim, "  (%d cpu)", f.NumCPU),
		seg(Normal, "  run %d ", f.ProcsRunning),
		seg(levelStyle(float64(f.ProcsBlocked), 4, 16), "blocked %d", f.ProcsBlocked),
	}
	if f.PSIAvail {
		l2 = append(l2, seg(Normal, "  PSI io some "), seg(levelStyle(f.PSISome, 20, 50), "%.0f%%", f.PSISome),
			seg(Normal, " full "), seg(levelStyle(f.PSIFull, 10, 30), "%.0f%%", f.PSIFull))
	}

	m := f.Mem
	l3 := Line{seg(Bold, "MEM "), seg(Normal, "total %s  avail %s  cached %s  ", Bytes(float64(m.MemTotal)), Bytes(float64(m.MemAvailable)), Bytes(float64(m.Cached))),
		seg(levelStyle(float64(m.Dirty), float64(m.MemTotal)/20+1, float64(m.MemTotal)/10+1), "dirty %s", Bytes(float64(m.Dirty))),
		seg(Normal, "  writeback %s", Bytes(float64(m.Writeback)))}
	if f.HasInst {
		in := f.Instance
		l3 = append(l3, seg(Bold, "   INSTANCE "), seg(Normal, "%s IOPS %sMB/s ", Num(in.IOPS(), 0), Num(in.MBps(), 1)),
			seg(pctStyle(in.IOPSPct), "IOPS %s", pctCell(in.IOPSPct).Text), seg(Normal, " "), seg(pctStyle(in.MBPct), "MB/s %s", pctCell(in.MBPct).Text))
	}

	return []Line{l1, l2, l3, mysqlLine(f.MySQL)}
}

func mysqlLine(m *mysqlmon.Frame) Line {
	if m == nil || !m.Enabled {
		return Line{seg(Bold, "SQL "), seg(Dim, "disabled")}
	}
	if !m.Connected {
		msg := m.Err
		if msg == "" {
			msg = "connecting..."
		}
		return Line{seg(Bold, "SQL "), seg(Crit, "%s not connected: ", m.Addr), seg(Dim, "%s", truncate(msg, 120))}
	}
	l := Line{seg(Bold, "SQL "), seg(Normal, "%s  ", shortVersion(m.Version)),
		seg(Normal, "redo %s/s  ", Bytes(m.Rate("Innodb_os_log_written"))),
		seg(Normal, "data W %s/s R %s/s  ", Bytes(m.Rate("Innodb_data_written")), Bytes(m.Rate("Innodb_data_read"))),
		seg(levelStyle(m.DirtyPct, 60, 85), "dirty %.0f%%", m.DirtyPct)}
	if m.CkptPct >= 0 {
		l = append(l, seg(Normal, "  ckpt "), seg(levelStyle(m.CkptPct, 75, 90), "%.0f%%", m.CkptPct))
	}
	l = append(l, seg(Normal, "  ins %s/s", Num(m.Rate("Innodb_rows_inserted"), 0)),
		seg(Normal, "  thr %0.f/%0.f", m.Gauges["Threads_running"], m.Gauges["Threads_connected"]))
	return l
}

func shortVersion(v string) string {
	f := strings.Fields(v)
	if len(f) == 0 {
		return "?"
	}
	return f[0]
}

func levelStyle(v, warn, crit float64) Style {
	switch {
	case v >= crit:
		return Crit
	case v >= warn:
		return Warn
	}
	return Normal
}

func hintLine(h advice.Hint) Line {
	switch h.Level {
	case advice.Crit:
		return Line{seg(Crit, "!! %s", h.Text)}
	case advice.Warn:
		return Line{seg(Warn, " ! %s", h.Text)}
	}
	return Line{seg(Dim, " i %s", h.Text)}
}

// visibleDevice decides whether a device row is shown.
func visibleDevice(d model.Device, st *State, detail bool) bool {
	if d.Kind == "part" && !(detail && st.ShowParts) {
		return false
	}
	if st.ShowIdle {
		return true
	}
	return d.IOPS() > 0 || len(d.Tags) > 0 || !d.Limit.IsZero() || len(d.Mounts) > 0 || d.EBS
}

func deviceMounts(f *model.Frame, d model.Device) string {
	ms := append([]string{}, d.Mounts...)
	if d.Kind == "disk" {
		for _, p := range f.Devices {
			if p.Parent == d.Name {
				ms = append(ms, p.Mounts...)
			}
		}
	}
	sort.Strings(ms)
	return strings.Join(ms, ",")
}

// DeviceTable lists block devices; detail adds request sizes, limits, volume ids.
func DeviceTable(f *model.Frame, st *State, detail bool) *Table {
	t := &Table{Title: "DEVICES", SortCol: -1}
	if detail {
		t.Columns = []Column{
			{Title: "DEVICE", Width: 14, Text: true}, {Title: "KIND", Width: 4, Text: true},
			{Title: "VOLUME", Width: 21, Text: true}, {Title: "MOUNT", Width: 16, Text: true}, {Title: "ROLE", Width: 11, Text: true},
			{Title: "r/s", Width: 7, Right: true}, {Title: "w/s", Width: 7, Right: true},
			{Title: "rMB/s", Width: 7, Right: true}, {Title: "wMB/s", Width: 7, Right: true},
			{Title: "rareq", Width: 6, Right: true}, {Title: "wareq", Width: 6, Right: true},
			{Title: "r_await", Width: 7, Right: true}, {Title: "w_await", Width: 7, Right: true},
			{Title: "aqu", Width: 6, Right: true}, {Title: "inflt", Width: 5, Right: true},
			{Title: "%util", Width: 5, Right: true}, {Title: "LIMIT", Width: 20, Text: true},
			{Title: "IOPS%", Width: 5, Right: true}, {Title: "MB/s%", Width: 5, Right: true},
		}
	} else {
		t.Columns = []Column{
			{Title: "DEVICE", Width: 14, Text: true}, {Title: "MOUNT", Width: 16, Text: true}, {Title: "ROLE", Width: 11, Text: true},
			{Title: "r/s", Width: 7, Right: true}, {Title: "w/s", Width: 7, Right: true},
			{Title: "rMB/s", Width: 7, Right: true}, {Title: "wMB/s", Width: 7, Right: true},
			{Title: "r_await", Width: 7, Right: true}, {Title: "w_await", Width: 7, Right: true},
			{Title: "aqu", Width: 6, Right: true}, {Title: "%util", Width: 5, Right: true},
			{Title: "IOPS%", Width: 5, Right: true}, {Title: "MB/s%", Width: 5, Right: true},
		}
	}
	add := func(d model.Device) {
		name := d.Label
		if d.Kind == "part" {
			name = " " + name
		}
		cells := []Cell{textCell(name)}
		if detail {
			cells = append(cells, textCell(d.Kind), textCell(d.VolumeID))
		}
		cells = append(cells, textCell(truncate(deviceMounts(f, d), 16)), Cell{Text: strings.Join(d.Tags, ","), Style: Good})
		cells = append(cells, numCell(d.RIOPS, 0), numCell(d.WIOPS, 0), numCell(d.RMBps, 1), numCell(d.WMBps, 1))
		if detail {
			cells = append(cells, numCell(d.RAreqKB, 0), numCell(d.WAreqKB, 0))
		}
		cells = append(cells, awaitCell(d.RAwait), awaitCell(d.WAwait), numCell(d.AquSz, 1))
		if detail {
			cells = append(cells, numCell(float64(d.InFlight), 0))
		}
		cells = append(cells, numCell(d.Util, 0))
		if detail {
			lim := "-"
			if !d.Limit.IsZero() {
				lim = d.Limit.String()
			}
			cells = append(cells, Cell{Text: lim, Style: Dim})
		}
		cells = append(cells, pctCell(d.IOPSPct), pctCell(d.MBPct))
		t.Rows = append(t.Rows, Row{Cells: cells})
	}
	// Keep partitions right under their disk.
	for _, d := range f.Devices {
		if d.Kind == "part" || !visibleDevice(d, st, detail) {
			continue
		}
		add(d)
		for _, p := range f.Devices {
			if p.Parent == d.Name && visibleDevice(p, st, detail) {
				add(p)
			}
		}
	}
	if f.HasInst {
		add(f.Instance)
		t.Rows[len(t.Rows)-1].Style = Bold
	}
	return t
}

func procCommand(p model.Proc) string {
	if p.Cmdline == "" {
		return "[" + p.Comm + "]"
	}
	return p.Cmdline
}

// ProcessTable lists processes by I/O.
func ProcessTable(f *model.Frame, st *State, detail bool) *Table {
	t := &Table{Title: "PROCESSES"}
	t.Columns = []Column{{Title: "PID", Width: 7, Right: true}}
	if detail {
		t.Columns = append(t.Columns, Column{Title: "PPID", Width: 7, Right: true})
	}
	t.Columns = append(t.Columns,
		Column{Title: "USER", Width: 8, Text: true}, Column{Title: "S", Width: 1, Text: true},
		Column{Title: "CPU%", Width: 6, Right: true}, Column{Title: "IODLY%", Width: 6, Right: true},
		Column{Title: "READ/s", Width: 7, Right: true}, Column{Title: "WRITE/s", Width: 7, Right: true})
	if detail {
		t.Columns = append(t.Columns, Column{Title: "RCHAR/s", Width: 7, Right: true}, Column{Title: "WCHAR/s", Width: 7, Right: true})
	}
	t.Columns = append(t.Columns, Column{Title: "COMMAND", Flex: true, Text: true})
	t.SortCol = indexOf(t.Columns, "WRITE/s")

	for _, p := range f.Procs {
		if !st.ShowIdle && p.ReadBps+p.WriteBps == 0 && p.State != 'D' && p.IODelayPct == 0 && (!detail || p.RCharBps+p.WCharBps == 0) {
			continue
		}
		cells := []Cell{{Text: strconv.Itoa(p.PID), Num: float64(p.PID)}}
		if detail {
			cells = append(cells, Cell{Text: strconv.Itoa(p.PPID), Num: float64(p.PPID)})
		}
		cells = append(cells, textCell(truncate(p.User, 8)), stateCell(p.State),
			numCell(p.CPUPct, 1), delayCell(p.IODelayPct, f.DelayAcct),
			bytesCell(p.ReadBps, p.IOOK), bytesCell(p.WriteBps, p.IOOK))
		if detail {
			cells = append(cells, bytesCell(p.RCharBps, p.IOOK), bytesCell(p.WCharBps, p.IOOK))
		}
		cells = append(cells, textCell(procCommand(p)))
		t.Rows = append(t.Rows, Row{Cells: cells})
	}
	return t
}

func delayCell(v float64, on bool) Cell {
	if !on {
		return Cell{Text: "-", Num: -1, Style: Dim}
	}
	c := numCell(v, 1)
	c.Style = levelStyleCell(v, 20, 50, c.Style)
	return c
}

func levelStyleCell(v, warn, crit float64, def Style) Style {
	if s := levelStyle(v, warn, crit); s != Normal {
		return s
	}
	return def
}

// ThreadTable lists mysqld threads.
func ThreadTable(f *model.Frame, st *State) *Table {
	t := &Table{Title: "MYSQLD THREADS", Columns: []Column{
		{Title: "TID", Width: 7, Right: true}, {Title: "NAME", Width: 34, Text: true}, {Title: "OS_NAME", Width: 15, Text: true},
		{Title: "S", Width: 1, Text: true}, {Title: "CPU%", Width: 6, Right: true}, {Title: "IODLY%", Width: 6, Right: true},
		{Title: "READ/s", Width: 7, Right: true}, {Title: "WRITE/s", Width: 7, Right: true}, {Title: "CONN", Width: 8, Right: true},
	}}
	t.SortCol = indexOf(t.Columns, "WRITE/s")
	for _, th := range f.Threads {
		if !st.ShowIdle && th.ReadBps+th.WriteBps == 0 && th.State != 'D' && th.IODelayPct == 0 && th.CPUPct < 1 {
			continue
		}
		conn := Cell{Text: "", Num: 0}
		if th.ConnID > 0 {
			conn = Cell{Text: strconv.FormatInt(th.ConnID, 10), Num: float64(th.ConnID)}
		}
		t.Rows = append(t.Rows, Row{Cells: []Cell{
			{Text: strconv.Itoa(th.TID), Num: float64(th.TID)}, textCell(truncate(th.Name, 34)), textCell(th.OSName),
			stateCell(th.State), numCell(th.CPUPct, 1), delayCell(th.IODelayPct, f.DelayAcct),
			bytesCell(th.ReadBps, th.IOOK), bytesCell(th.WriteBps, th.IOOK), conn,
		}})
	}
	return t
}

// ConnTable lists active MySQL connections with the I/O of their threads.
func ConnTable(f *model.Frame, st *State) *Table {
	t := &Table{Title: "ACTIVE CONNECTIONS", Columns: []Column{
		{Title: "ID", Width: 8, Right: true}, {Title: "USER", Width: 10, Text: true}, {Title: "DB", Width: 10, Text: true},
		{Title: "CMD", Width: 7, Text: true}, {Title: "TIME", Width: 6, Right: true}, {Title: "STATE", Width: 18, Text: true},
		{Title: "READ/s", Width: 7, Right: true}, {Title: "WRITE/s", Width: 7, Right: true}, {Title: "CPU%", Width: 5, Right: true},
		{Title: "INFO", Flex: true, Text: true},
	}}
	t.SortCol = indexOf(t.Columns, "TIME")
	m := f.MySQL
	if m == nil || !m.Connected {
		return t
	}
	byConn := f.ThreadsByConn()
	for _, c := range m.Conns {
		th, ok := byConn[c.ID]
		cpu := Cell{Text: "-", Num: -1, Style: Dim}
		if ok {
			cpu = numCell(th.CPUPct, 0)
		}
		t.Rows = append(t.Rows, Row{Cells: []Cell{
			{Text: strconv.FormatInt(c.ID, 10), Num: float64(c.ID)}, textCell(truncate(c.User, 10)), textCell(truncate(c.DB, 10)),
			textCell(truncate(c.Command, 7)), {Text: strconv.FormatInt(c.Time, 10), Num: float64(c.Time)},
			textCell(truncate(c.State, 18)), bytesCell(th.ReadBps, ok && th.IOOK), bytesCell(th.WriteBps, ok && th.IOOK), cpu,
			textCell(c.Info),
		}})
	}
	return t
}

// CPUTable lists per-cpu utilisation.
func CPUTable(f *model.Frame) *Table {
	t := &Table{Title: "CPU", SortCol: -1, Columns: []Column{
		{Title: "CPU", Width: 5, Text: true}, {Title: "usr", Width: 6, Right: true}, {Title: "sys", Width: 6, Right: true},
		{Title: "iowait", Width: 6, Right: true}, {Title: "irq", Width: 6, Right: true}, {Title: "steal", Width: 6, Right: true},
		{Title: "idle", Width: 6, Right: true}, {Title: "busy", Flex: true, Text: true},
	}}
	row := func(name string, c model.CPU) Row {
		busy := 100 - c.Idle - c.IOWait
		return Row{Cells: []Cell{
			textCell(name), numCell(c.User, 1), numCell(c.Sys, 1),
			{Text: Num(c.IOWait, 1), Num: c.IOWait, Style: levelStyle(c.IOWait, 20, 40)}, numCell(c.IRQ, 1),
			{Text: Num(c.Steal, 1), Num: c.Steal, Style: levelStyle(c.Steal, 5, 10)}, numCell(c.Idle, 1),
			{Text: bar(busy, c.IOWait, 40), Num: busy},
		}}
	}
	t.Rows = append(t.Rows, row("all", f.CPU))
	t.Rows[0].Style = Bold
	for i, c := range f.PerCPU {
		t.Rows = append(t.Rows, row("cpu"+strconv.Itoa(i), c))
	}
	return t
}

func bar(busy, iowait float64, width int) string {
	b := int(busy/100*float64(width) + 0.5)
	w := int(iowait/100*float64(width) + 0.5)
	if b < 0 {
		b = 0
	}
	if b+w > width {
		w = width - b
	}
	if w < 0 {
		w = 0
	}
	return strings.Repeat("#", b) + strings.Repeat("w", w) + strings.Repeat(".", width-b-w)
}

func mysqlNotes(f *model.Frame, hints []advice.Hint) []Line {
	m := f.MySQL
	var out []Line
	if m == nil || !m.Enabled {
		return []Line{{seg(Dim, "MySQL monitoring disabled (--no-mysql)")}}
	}
	if !m.Connected {
		return []Line{{seg(Crit, "MySQL %s not connected: ", m.Addr), seg(Normal, "%s", m.Err)},
			{seg(Dim, "connection: -u/-p/-h/-P/-S, MYSQL_PWD, or ~/.my.cnf [client]; needs PROCESS and SELECT on performance_schema")}}
	}
	ps := pageSize(m.VarFloat("innodb_page_size"))
	out = append(out,
		Line{seg(Bold, "InnoDB  "), seg(Normal, "redo %s/s (fsync %s/s)  data W %s/s (%s/s) R %s/s (%s/s)  fsync %s/s  flushed %s pg/s  dblwr %s/s",
			Bytes(m.Rate("Innodb_os_log_written")), Num(m.Rate("Innodb_os_log_fsyncs"), 0),
			Bytes(m.Rate("Innodb_data_written")), Num(m.Rate("Innodb_data_writes"), 0),
			Bytes(m.Rate("Innodb_data_read")), Num(m.Rate("Innodb_data_reads"), 0),
			Num(m.Rate("Innodb_data_fsyncs"), 0), Num(m.Rate("Innodb_buffer_pool_pages_flushed"), 0),
			Bytes(m.Rate("Innodb_dblwr_pages_written")*ps))},
	)
	bp := Line{seg(Bold, "BufPool "), seg(levelStyle(m.DirtyPct, 60, 85), "dirty %.1f%%", m.DirtyPct),
		seg(Normal, " (%s / %s pages)  ", Num(m.Gauges["Innodb_buffer_pool_pages_dirty"], 0), Num(m.Gauges["Innodb_buffer_pool_pages_total"], 0)),
		seg(levelStyle(m.Rate("Innodb_buffer_pool_wait_free"), 0.01, 10), "wait_free %s/s", Num(m.Rate("Innodb_buffer_pool_wait_free"), 0)),
		seg(levelStyle(m.Rate("Innodb_log_waits"), 0.01, 10), "  log_waits %s/s", Num(m.Rate("Innodb_log_waits"), 0)),
		seg(Normal, "  disk reads %s/s", Num(m.Rate("Innodb_buffer_pool_reads"), 0))}
	if m.CkptPct >= 0 {
		bp = append(bp, seg(Normal, "  ckpt age %s / %s ", Bytes(m.CkptAge), Bytes(m.CkptCap)), seg(levelStyle(m.CkptPct, 75, 90), "(%.0f%%)", m.CkptPct))
	}
	out = append(out, bp,
		Line{seg(Bold, "Rows    "), seg(Normal, "ins %s/s  upd %s/s  del %s/s  read %s/s   QPS %s  commit %s/s  threads %0.f running / %0.f connected",
			Num(m.Rate("Innodb_rows_inserted"), 0), Num(m.Rate("Innodb_rows_updated"), 0), Num(m.Rate("Innodb_rows_deleted"), 0),
			Num(m.Rate("Innodb_rows_read"), 0), Num(m.Rate("Questions"), 0), Num(m.Rate("Com_commit"), 0),
			m.Gauges["Threads_running"], m.Gauges["Threads_connected"])},
		Line{seg(Bold, "Config  "), seg(Normal, "trx_commit=%s sync_binlog=%s log_bin=%s doublewrite=%s io_capacity=%s/%s flush=%s redo=%s bp=%s",
			v(m, "innodb_flush_log_at_trx_commit"), v(m, "sync_binlog"), v(m, "log_bin"), v(m, "innodb_doublewrite"),
			v(m, "innodb_io_capacity"), v(m, "innodb_io_capacity_max"), v(m, "innodb_flush_method"),
			Bytes(m.CkptCap), Bytes(m.VarFloat("innodb_buffer_pool_size")))},
	)
	if len(m.Paths) > 0 {
		l := Line{seg(Bold, "Paths   ")}
		for _, role := range []string{"data", "redo", "binlog", "undo", "tmp"} {
			p, ok := m.Paths[role]
			if !ok {
				continue
			}
			dev := "?"
			if d, ok := f.DeviceByTag(role); ok {
				dev = d.Label
			}
			l = append(l, seg(Good, "%s", role), seg(Normal, "=%s→%s  ", p, dev))
		}
		out = append(out, l)
	}
	if m.Err != "" {
		out = append(out, Line{seg(Warn, "%s", m.Err)})
	}
	if len(hints) > 0 {
		out = append(out, Line{})
		for _, h := range hints {
			out = append(out, hintLine(h))
		}
	}
	return out
}

func v(m *mysqlmon.Frame, name string) string {
	if s := m.Var(name); s != "" {
		return s
	}
	return "?"
}

func pageSize(v float64) float64 {
	if v <= 0 {
		return 16384
	}
	return v
}

func indexOf(cols []Column, title string) int {
	for i, c := range cols {
		if c.Title == title {
			return i
		}
	}
	return -1
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "~"
}

// Clock is used for batch timestamps.
func Clock(t time.Time) string { return t.Format("2006-01-02T15:04:05") }

// HelpLines is the help screen.
func HelpLines() []Line {
	h := func(k, d string) Line { return Line{seg(Bold, "  %-12s", k), seg(Normal, "%s", d)} }
	return []Line{
		{seg(Title, "dbiotop — I/O bottleneck monitor for MySQL hosts")},
		{},
		{seg(Bold, "Modes")},
		h("O", "overview: devices + processes"),
		h("D", "devices in detail (iostat -x, limits, EBS volume ids)"),
		h("P", "processes by I/O"),
		h("T", "mysqld threads (names from performance_schema)"),
		h("M", "MySQL/InnoDB: redo, flushing, checkpoint, config, active connections with I/O"),
		h("C", "per-cpu utilisation"),
		{},
		{seg(Bold, "Keys")},
		h("↑ ↓ PgUp PgDn", "scroll   Home/End  top/bottom"),
		h("< >", "sort column   r  reverse sort"),
		h("/ or f", "filter rows   c  clear filter"),
		h("i", "show/hide idle rows"),
		h("a", "show/hide partitions (D)"),
		h("s", "set refresh interval"),
		h("p", "pause / resume    space  refresh now"),
		h("q  Ctrl-C", "quit"),
		{},
		{seg(Bold, "Notes")},
		{Seg{"  MB/s = MiB/s. IOPS% / MB/s% are against --limit values (EBS quotes MiB/s).", Normal}},
		{Seg{"  %util is busy time; on NVMe/EBS it reaches 100% long before the volume is saturated —", Normal}},
		{Seg{"  judge saturation by IOPS%/MB/s%, await and aqu instead.", Normal}},
		{Seg{"  READ/WRITE per process are storage bytes (/proc/pid/io). Buffered writes count when dirtied;", Normal}},
		{Seg{"  the later write-back is done by kernel threads. Reading other users' processes needs root.", Normal}},
		{Seg{"  IODLY% needs kernel.task_delayacct=1 (sysctl -w kernel.task_delayacct=1).", Normal}},
		{},
		{seg(Dim, "  press any key to return")},
	}
}

// Summary is a one-line frame description for debugging.
func Summary(f *model.Frame) string {
	return fmt.Sprintf("%s cpu iowait=%.1f devices=%d procs=%d", Clock(f.At), f.CPU.IOWait, len(f.Devices), len(f.Procs))
}
