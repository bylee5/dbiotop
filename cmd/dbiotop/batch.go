package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"sort"

	"golang.org/x/term"

	"github.com/bylee5/dbiotop/internal/advice"
	"github.com/bylee5/dbiotop/internal/app"
	"github.com/bylee5/dbiotop/internal/model"
	"github.com/bylee5/dbiotop/internal/mysqlmon"
	"github.com/bylee5/dbiotop/internal/view"
)

// runBatch prints one block per sample until count samples or ctx ends.
// The first frame (no rates yet) is skipped.
func runBatch(ctx context.Context, loop *app.Loop, st *view.State, o *options) error {
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	enc := json.NewEncoder(w)
	st.ShowIdle = false
	n, header := 0, true
	for {
		select {
		case <-ctx.Done():
			return nil
		case f := <-loop.Frames():
			if f.Interval <= 0 {
				continue
			}
			if o.jsonOut {
				if err := enc.Encode(jsonFrame(f, o.top)); err != nil {
					return err
				}
			} else {
				s := view.Build(f, st)
				if s.Main != nil {
					t := s.Main
					if st.Mode != view.Devices && st.Mode != view.CPUs && len(t.Rows) > o.top {
						t.Rows = t.Rows[:o.top]
					}
					w.WriteString(t.TSV([]string{"time"}, []string{view.Clock(f.At)}, header))
					header = false
				}
			}
			w.Flush()
			n++
			if o.count > 0 && n >= o.count {
				return nil
			}
		}
	}
}

type jsonMySQL struct {
	Connected bool               `json:"connected"`
	Error     string             `json:"error,omitempty"`
	Version   string             `json:"version,omitempty"`
	DirtyPct  float64            `json:"dirty_pct"`
	CkptAge   float64            `json:"checkpoint_age"`
	CkptCap   float64            `json:"redo_capacity"`
	CkptPct   float64            `json:"checkpoint_pct"`
	Rates     map[string]float64 `json:"rates,omitempty"`
	Vars      map[string]string  `json:"vars,omitempty"`
	Conns     []mysqlmon.Conn    `json:"connections,omitempty"`
}

type jsonOut struct {
	Time      string         `json:"time"`
	Interval  float64        `json:"interval"`
	Host      string         `json:"host"`
	CPU       model.CPU      `json:"cpu"`
	Running   uint64         `json:"procs_running"`
	Blocked   uint64         `json:"procs_blocked"`
	PSISome   *float64       `json:"psi_io_some,omitempty"`
	PSIFull   *float64       `json:"psi_io_full,omitempty"`
	Dirty     uint64         `json:"mem_dirty"`
	Writeback uint64         `json:"mem_writeback"`
	Devices   []model.Device `json:"devices"`
	Instance  *model.Device  `json:"instance,omitempty"`
	Procs     []model.Proc   `json:"processes"`
	Threads   []model.Thread `json:"mysqld_threads,omitempty"`
	MySQL     *jsonMySQL     `json:"mysql,omitempty"`
	Hints     []string       `json:"hints,omitempty"`
}

func jsonFrame(f *model.Frame, top int) jsonOut {
	out := jsonOut{
		Time: view.Clock(f.At), Interval: f.Interval, Host: f.Host, CPU: f.CPU,
		Running: f.ProcsRunning, Blocked: f.ProcsBlocked, Dirty: f.Mem.Dirty, Writeback: f.Mem.Writeback,
		Devices: []model.Device{}, Procs: []model.Proc{},
	}
	if f.PSIAvail {
		out.PSISome, out.PSIFull = &f.PSISome, &f.PSIFull
	}
	for _, d := range f.Devices {
		if d.Kind != "part" && (d.IOPS() > 0 || len(d.Tags) > 0 || d.EBS) {
			out.Devices = append(out.Devices, d)
		}
	}
	if f.HasInst {
		in := f.Instance
		out.Instance = &in
	}
	procs := append([]model.Proc{}, f.Procs...)
	sort.Slice(procs, func(i, j int) bool {
		return procs[i].ReadBps+procs[i].WriteBps > procs[j].ReadBps+procs[j].WriteBps
	})
	for _, p := range procs {
		if len(out.Procs) >= top || p.ReadBps+p.WriteBps == 0 {
			break
		}
		out.Procs = append(out.Procs, p)
	}
	ths := append([]model.Thread{}, f.Threads...)
	sort.Slice(ths, func(i, j int) bool { return ths[i].ReadBps+ths[i].WriteBps > ths[j].ReadBps+ths[j].WriteBps })
	for _, t := range ths {
		if len(out.Threads) >= top || t.ReadBps+t.WriteBps == 0 {
			break
		}
		out.Threads = append(out.Threads, t)
	}
	if m := f.MySQL; m != nil && m.Enabled {
		jm := &jsonMySQL{Connected: m.Connected, Error: m.Err, Version: m.Version,
			DirtyPct: m.DirtyPct, CkptAge: m.CkptAge, CkptCap: m.CkptCap, CkptPct: m.CkptPct, Rates: m.Rates, Vars: m.Vars}
		if len(m.Conns) > top {
			jm.Conns = m.Conns[:top]
		} else {
			jm.Conns = m.Conns
		}
		out.MySQL = jm
	}
	for _, h := range advice.Evaluate(f) {
		out.Hints = append(out.Hints, h.Level.String()+" "+h.Text)
	}
	return out
}

// runSnapshot waits for the first frame with rates, waiting one more
// interval when MySQL has not produced rates yet, and prints it as text.
func runSnapshot(ctx context.Context, loop *app.Loop, st *view.State, o *options) error {
	width := o.width
	if width <= 0 {
		if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
			width = w
		} else {
			width = 160
		}
	}
	tries := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case f := <-loop.Frames():
			if f.Interval <= 0 {
				continue
			}
			tries++
			if m := f.MySQL; tries < 3 && m != nil && m.Enabled && (!m.Connected || m.Interval <= 0) {
				continue
			}
			_, err := os.Stdout.WriteString(view.Build(f, st).PlainText(width, o.top))
			return err
		}
	}
}
