package model

import (
	"math"
	"testing"
	"time"

	"github.com/bylee5/dbiotop/internal/limits"
	"github.com/bylee5/dbiotop/internal/mysqlmon"
	"github.com/bylee5/dbiotop/internal/procfs"
	"github.com/bylee5/dbiotop/internal/sampler"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func static() *sampler.Static {
	return &sampler.Static{
		Host: "db01",
		BlockDevs: map[string]procfs.BlockDev{
			"nvme0n1": {Name: "nvme0n1", Model: "Amazon Elastic Block Store", VolumeID: "vol-root", Partitions: []string{"nvme0n1p1"}},
			"nvme1n1": {Name: "nvme1n1", Model: "Amazon Elastic Block Store", VolumeID: "vol-data"},
			"nvme2n1": {Name: "nvme2n1", Model: "Amazon Elastic Block Store", VolumeID: "vol-log"},
			"dm-0":    {Name: "dm-0", DMName: "vg-data", Slaves: []string{"nvme1n1"}},
			"loop0":   {Name: "loop0"},
		},
		Mounts: []procfs.Mount{
			{DevKey: "259:1", MountPoint: "/"},
			{DevKey: "253:0", MountPoint: "/var/lib/mysql"},
			{DevKey: "259:3", MountPoint: "/binlog"},
		},
	}
}

func snap(at time.Time, scale uint64) *sampler.Snapshot {
	s := &sampler.Snapshot{
		At:     at,
		Static: static(),
		Stat: procfs.Stat{
			CPU:    procfs.CPUTimes{User: 100 * scale, System: 50 * scale, Idle: 800 * scale, IOWait: 50 * scale},
			PerCPU: []procfs.CPUTimes{{User: 100 * scale, Idle: 900 * scale}},
		},
		PSIIO: procfs.PSI{Available: true, Some: procfs.PSILine{Total: 250000 * scale}, Full: procfs.PSILine{Total: 100000 * scale}},
		Disks: map[string]procfs.DiskStat{
			"nvme0n1":   {Major: 259, Minor: 0, Name: "nvme0n1"},
			"nvme0n1p1": {Major: 259, Minor: 1, Name: "nvme0n1p1"},
			// 1000 writes of 64 KiB (128 sectors) per step, 2 ms each.
			"nvme1n1": {Major: 259, Minor: 2, Name: "nvme1n1",
				ReadIOs: 100 * scale, ReadSectors: 800 * scale, ReadTicks: 50 * scale,
				WriteIOs: 1000 * scale, WriteSectors: 128000 * scale, WriteTicks: 2000 * scale,
				IOTicks: 900 * scale, TimeInQueue: 4000 * scale, InFlight: 7},
			"nvme2n1": {Major: 259, Minor: 3, Name: "nvme2n1", WriteIOs: 10 * scale, WriteSectors: 80 * scale},
			"dm-0":    {Major: 253, Minor: 0, Name: "dm-0", WriteIOs: 1000 * scale, WriteSectors: 128000 * scale},
			"loop0":   {Major: 7, Minor: 0, Name: "loop0", ReadIOs: 5 * scale},
		},
		Procs: map[int]sampler.ProcSample{
			10: {Stat: procfs.ProcStat{PID: 10, Comm: "mysqld", State: 'D', StartTime: 5, UTime: 100 * scale, BlkIO: 30 * scale},
				IO: procfs.ProcIO{WriteBytes: 50 << 20 * scale, ReadBytes: 1 << 20 * scale}, IOOK: true},
			20: {Stat: procfs.ProcStat{PID: 20, Comm: "myloader", StartTime: 7 + scale}, // restarted every step
				IO: procfs.ProcIO{ReadBytes: 999 * scale}, IOOK: true},
			30: {Stat: procfs.ProcStat{PID: 30, Comm: "secret", StartTime: 1}},
		},
		Threads: map[int][]sampler.ThreadSample{
			10: {
				{TID: 11, Stat: procfs.ProcStat{Comm: "ib_pg_flush_co", StartTime: 6}, IO: procfs.ProcIO{WriteBytes: 40 << 20 * scale}, IOOK: true},
				{TID: 12, Stat: procfs.ProcStat{Comm: "connection", StartTime: 6}, IO: procfs.ProcIO{WriteBytes: 10 << 20 * scale}, IOOK: true},
			},
		},
	}
	return s
}

func TestCompute(t *testing.T) {
	t0 := time.Now()
	prev, cur := snap(t0, 1), snap(t0.Add(2*time.Second), 3) // counters advance 2 steps over 2 s
	lim := limits.NewSet()
	lim.Devices["vol-data"] = limits.Limit{IOPS: 2000, MBps: 250}
	lim.Instance = limits.Limit{IOPS: 10000, MBps: 1000}
	my := &mysqlmon.Frame{
		Enabled: true, Connected: true,
		Paths:     map[string]string{"data": "/var/lib/mysql", "redo": "/var/lib/mysql", "binlog": "/binlog"},
		OSThreads: map[int]mysqlmon.PSThread{12: {OSID: 12, Name: "one_connection", ConnID: 42}},
	}
	f := Compute(prev, cur, lim, my)

	if !near(f.Interval, 2) {
		t.Fatalf("interval %v", f.Interval)
	}
	// CPU: deltas user 200 sys 100 idle 1600 iowait 100 of 2000.
	if !near(f.CPU.User, 10) || !near(f.CPU.IOWait, 5) || !near(f.CPU.Idle, 80) {
		t.Errorf("cpu %+v", f.CPU)
	}
	// PSI: 500000 us of 2 s = 25 %.
	if !near(f.PSISome, 25) || !near(f.PSIFull, 10) {
		t.Errorf("psi some %v full %v", f.PSISome, f.PSIFull)
	}

	dev := map[string]Device{}
	for _, d := range f.Devices {
		dev[d.Name] = d
	}
	if _, ok := dev["loop0"]; ok {
		t.Error("loop devices must be hidden")
	}
	d := dev["nvme1n1"]
	// 2000 writes / 2 s, 256000 sectors * 512 B / 2 s = 62.5 MiB/s
	if !near(d.WIOPS, 1000) || !near(d.RIOPS, 100) || !near(d.WMBps, 62.5) {
		t.Errorf("rates: w/s %v r/s %v wMB/s %v", d.WIOPS, d.RIOPS, d.WMBps)
	}
	if !near(d.WAwait, 2) || !near(d.WAreqKB, 64) || !near(d.Util, 90) || !near(d.AquSz, 4) || d.InFlight != 7 {
		t.Errorf("iostat: await %v areq %v util %v aqu %v", d.WAwait, d.WAreqKB, d.Util, d.AquSz)
	}
	if !near(d.IOPSPct, 55) || !near(d.MBPct, 100*(62.5+d.RMBps)/250) {
		t.Errorf("limit pct: iops %v mb %v", d.IOPSPct, d.MBPct)
	}
	// data/redo live on dm-0 -> slave nvme1n1; binlog on nvme2n1.
	if !has(d.Tags, "data") || !has(d.Tags, "redo") || !has(dev["dm-0"].Tags, "data") || !has(dev["nvme2n1"].Tags, "binlog") {
		t.Errorf("tags: nvme1n1 %v dm-0 %v nvme2n1 %v", d.Tags, dev["dm-0"].Tags, dev["nvme2n1"].Tags)
	}
	if dev["dm-0"].Label != "vg-data" || dev["dm-0"].Kind != "dm" || dev["nvme0n1p1"].Kind != "part" || dev["nvme0n1p1"].Parent != "nvme0n1" {
		t.Errorf("kinds: %+v %+v", dev["dm-0"], dev["nvme0n1p1"])
	}
	if dev["nvme2n1"].IOPSPct != -1 {
		t.Error("no limit should give -1")
	}
	// Instance sums EBS disks only (not dm-0): 1100 + 10 IOPS.
	if !f.HasInst || !near(f.Instance.IOPS(), 1110) || !near(f.Instance.IOPSPct, 11.1) {
		t.Errorf("instance %+v", f.Instance)
	}

	procs := map[int]Proc{}
	for _, p := range f.Procs {
		procs[p.PID] = p
	}
	m := procs[10]
	if !near(m.WriteBps, 50<<20) || !near(m.ReadBps, 1<<20) || !near(m.CPUPct, 100) || !near(m.IODelayPct, 30) {
		t.Errorf("mysqld %+v", m)
	}
	if !procs[20].New || procs[20].ReadBps != 0 {
		t.Errorf("pid reuse must reset rates: %+v", procs[20])
	}
	if f.IODenied != 1 || procs[30].IOOK {
		t.Errorf("denied %d", f.IODenied)
	}

	var conn Thread
	for _, th := range f.Threads {
		if th.TID == 12 {
			conn = th
		}
	}
	if conn.Name != "one_connection" || conn.ConnID != 42 || !near(conn.WriteBps, 10<<20) {
		t.Errorf("thread mapping %+v", conn)
	}
	if got := f.ThreadsByConn()[42].TID; got != 12 {
		t.Errorf("ThreadsByConn %d", got)
	}
	if dd, ok := f.DeviceByTag("data"); !ok || dd.Name != "nvme1n1" {
		t.Errorf("DeviceByTag(data) = %v %v", dd.Name, ok)
	}
}

func TestComputeFirstSample(t *testing.T) {
	cur := snap(time.Now(), 5)
	f := Compute(nil, cur, nil, nil)
	if f.Interval != 0 {
		t.Errorf("interval %v", f.Interval)
	}
	for _, d := range f.Devices {
		if d.IOPS() != 0 || d.Util != 0 {
			t.Errorf("first sample must have zero rates: %+v", d)
		}
	}
	for _, p := range f.Procs {
		if p.New || p.WriteBps != 0 {
			t.Errorf("first sample proc %+v", p)
		}
	}
}

func TestCounterReset(t *testing.T) {
	t0 := time.Now()
	f := Compute(snap(t0, 5), snap(t0.Add(time.Second), 1), nil, nil)
	for _, d := range f.Devices {
		if d.IOPS() != 0 {
			t.Errorf("counters going backwards must not produce rates: %s %v", d.Name, d.IOPS())
		}
	}
}

func has(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func TestMySQLPathsUseMySQLDNamespace(t *testing.T) {
	t0 := time.Now()
	prev, cur := snap(t0, 1), snap(t0.Add(time.Second), 2)
	// In our namespace nothing is mounted at /data; in mysqld's it is nvme2n1.
	cur.MySQLDMounts = []procfs.Mount{{DevKey: "259:1", MountPoint: "/"}, {DevKey: "259:3", Root: "/vol", MountPoint: "/data"}}
	my := &mysqlmon.Frame{Enabled: true, Connected: true, Paths: map[string]string{"data": "/data/mysql"}}
	f := Compute(prev, cur, nil, my)
	if d, ok := f.DeviceByTag("data"); !ok || d.Name != "nvme2n1" {
		t.Errorf("data device = %q %v, want nvme2n1", d.Name, ok)
	}
}
