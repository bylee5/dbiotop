package view

import (
	"strings"
	"testing"
	"time"

	"github.com/bylee5/dbiotop/internal/advice"
	"github.com/bylee5/dbiotop/internal/limits"
	"github.com/bylee5/dbiotop/internal/model"
	"github.com/bylee5/dbiotop/internal/mysqlmon"
)

func frame() *model.Frame {
	return &model.Frame{
		At: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC), Interval: 1, Host: "db01", NumCPU: 2,
		CPU:    model.CPU{User: 10, Sys: 5, IOWait: 45, Idle: 40},
		PerCPU: []model.CPU{{User: 10, IOWait: 50, Idle: 40}, {User: 10, IOWait: 40, Idle: 50}},
		Devices: []model.Device{
			{Name: "nvme1n1", Label: "nvme1n1", VolumeID: "vol-data", EBS: true, Kind: "disk", Tags: []string{"data"},
				WIOPS: 2980, WMBps: 110, WAwait: 14, AquSz: 12, Util: 100,
				Limit: limits.Limit{IOPS: 3000, MBps: 125}, IOPSPct: 99.3, MBPct: 88},
			{Name: "nvme1n1p1", Label: "nvme1n1p1", Kind: "part", Parent: "nvme1n1", Mounts: []string{"/var/lib/mysql"}, IOPSPct: -1, MBPct: -1},
			{Name: "nvme0n1", Label: "nvme0n1", EBS: true, Kind: "disk", WIOPS: 3, IOPSPct: -1, MBPct: -1},
			{Name: "loopish", Label: "sdz", Kind: "disk", IOPSPct: -1, MBPct: -1}, // idle, hidden
		},
		Procs: []model.Proc{
			{PID: 10, User: "mysql", State: 'D', Comm: "mysqld", Cmdline: "/usr/sbin/mysqld", WriteBps: 100 << 20, IOOK: true},
			{PID: 20, User: "root", State: 'S', Comm: "myloader", Cmdline: "myloader -d /backup", ReadBps: 5 << 20, IOOK: true},
			{PID: 30, User: "root", State: 'S', Comm: "bash", IOOK: true},
			{PID: 40, User: "root", State: 'D', Comm: "jbd2/nvme1n1p1", IOOK: false},
		},
		Threads: []model.Thread{
			{PID: 10, TID: 11, Name: "page_flush_coordinator_thread", OSName: "ib_pg_flush_co", WriteBps: 80 << 20, IOOK: true},
			{PID: 10, TID: 12, Name: "one_connection", OSName: "connection", WriteBps: 1 << 20, IOOK: true, ConnID: 42},
		},
		DelayAcct: true,
		IODenied:  1,
		MySQL: &mysqlmon.Frame{
			Enabled: true, Connected: true, Version: "8.0.40 MySQL Community Server", Interval: 1,
			Vars: map[string]string{"innodb_flush_log_at_trx_commit": "1", "log_bin": "ON", "sync_binlog": "1",
				"innodb_doublewrite": "ON", "innodb_io_capacity": "200", "innodb_io_capacity_max": "4000", "innodb_max_dirty_pages_pct": "90"},
			Gauges:   map[string]float64{"Threads_running": 3, "Threads_connected": 10},
			Rates:    map[string]float64{"Innodb_os_log_written": 20 << 20, "Innodb_rows_inserted": 50000, "Innodb_buffer_pool_wait_free": 12},
			DirtyPct: 80, CkptAge: 1.9e9, CkptCap: 2e9, CkptPct: 95,
			Paths: map[string]string{"data": "/var/lib/mysql"},
			Conns: []mysqlmon.Conn{{ID: 42, User: "root", Command: "Query", Time: 30, State: "update", Info: "INSERT INTO t VALUES ..."}},
		},
	}
}

func TestBuildAllModes(t *testing.T) {
	f := frame()
	for _, m := range Modes {
		st := NewState(m)
		s := Build(f, st)
		if len(s.Header) < 4 {
			t.Errorf("%c: header too short", m)
		}
		if s.Main == nil {
			t.Errorf("%c: no main table", m)
			continue
		}
		for _, r := range s.Main.Rows {
			if len(r.Cells) != len(s.Main.Columns) {
				t.Fatalf("%c: row has %d cells for %d columns", m, len(r.Cells), len(s.Main.Columns))
			}
		}
		for _, tb := range s.Fixed {
			for _, r := range tb.Rows {
				if len(r.Cells) != len(tb.Columns) {
					t.Fatalf("%c fixed: row has %d cells for %d columns", m, len(r.Cells), len(tb.Columns))
				}
			}
		}
	}
	if s := Build(nil, NewState(Overview)); len(s.Header) != 1 {
		t.Error("nil frame")
	}
}

func TestProcessTableFilterSort(t *testing.T) {
	f := frame()
	st := NewState(Processes)
	s := Build(f, st)
	// bash is idle and hidden; jbd2 is in D state and shown with "?" I/O.
	if len(s.Main.Rows) != 3 {
		t.Fatalf("rows %d", len(s.Main.Rows))
	}
	if s.Main.Rows[0].Cells[0].Text != "10" {
		t.Errorf("default sort by WRITE/s, first pid %s", s.Main.Rows[0].Cells[0].Text)
	}
	st.ShowIdle = true
	if n := len(Build(f, st).Main.Rows); n != 4 {
		t.Errorf("show idle rows %d", n)
	}
	st.Filter = "MYLOADER"
	if s := Build(f, st); len(s.Main.Rows) != 1 || s.Main.Rows[0].Cells[0].Text != "20" {
		t.Errorf("filter: %d rows", len(s.Main.Rows))
	}
	st.Filter = ""
	st.Sort[Processes] = SortState{Col: 0, Asc: true, Set: true}
	if s := Build(f, st); s.Main.Rows[0].Cells[0].Text != "10" || s.Main.Rows[3].Cells[0].Text != "40" {
		t.Error("sort by pid ascending")
	}
}

func TestDeviceTable(t *testing.T) {
	f := frame()
	st := NewState(Devices)
	s := Build(f, st)
	names := []string{}
	for _, r := range s.Main.Rows {
		names = append(names, strings.TrimSpace(r.Cells[0].Text))
	}
	if strings.Join(names, ",") != "nvme1n1,nvme0n1" {
		t.Errorf("devices %v", names)
	}
	row := s.Main.Rows[0]
	if row.Cells[2].Text != "vol-data" || row.Cells[3].Text != "/var/lib/mysql" || row.Cells[4].Text != "data" {
		t.Errorf("volume/mount/role: %q %q %q", row.Cells[2].Text, row.Cells[3].Text, row.Cells[4].Text)
	}
	last := row.Cells[len(row.Cells)-2]
	if last.Text != "99%" || last.Style != Crit {
		t.Errorf("IOPS%% cell %+v", last)
	}
	st.ShowParts = true
	if n := len(Build(f, st).Main.Rows); n != 3 {
		t.Errorf("with partitions %d rows", n)
	}
}

func TestConnTableJoinsThreadIO(t *testing.T) {
	s := Build(frame(), NewState(MySQL))
	if len(s.Main.Rows) != 1 || s.Main.Rows[0].Cells[7].Text != "1.0M" {
		t.Errorf("conn row %+v", s.Main.Rows)
	}
	text := ""
	for _, l := range s.Notes {
		text += l.Text() + "\n"
	}
	for _, want := range []string{"ckpt age", "trx_commit=1", "체크포인트 나이 95%", "free page 대기"} {
		if !strings.Contains(text, want) {
			t.Errorf("mysql notes missing %q:\n%s", want, text)
		}
	}
}

func TestAdvice(t *testing.T) {
	hs := advice.Evaluate(frame())
	if len(hs) == 0 || hs[0].Level != advice.Crit {
		t.Fatalf("first hint should be critical: %+v", hs)
	}
	all := ""
	for _, h := range hs {
		all += h.Text + "\n"
	}
	for _, want := range []string{"nvme1n1(vol-data) IOPS 한도 99%", "쓰기 지연 14.0ms", "innodb_io_capacity_max(4000)", "sync_binlog=1", "한도 미설정", "권한 없음"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing hint %q in:\n%s", want, all)
		}
	}
}

func TestFormat(t *testing.T) {
	for in, want := range map[float64]string{0: "0", 512: "512", 1536: "1.5K", 118.2 * 1024 * 1024: "118.2M", 150 * 1024: "150.0K"} {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%v) = %q want %q", in, got, want)
		}
	}
	if Num(2980.4, 0) != "2980" || Num(12.34, 1) != "12.3" || Num(250000, 0) != "250k" {
		t.Errorf("Num: %s %s %s", Num(2980.4, 0), Num(12.34, 1), Num(250000, 0))
	}
	if m, ok := ParseMode("mysql"); !ok || m != MySQL {
		t.Error("ParseMode mysql")
	}
	if m, ok := ParseMode("d"); !ok || m != Devices {
		t.Error("ParseMode d")
	}
}
