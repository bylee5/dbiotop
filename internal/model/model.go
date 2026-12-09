// Package model turns two sampler snapshots into per-second figures:
// iostat -x style device stats, CPU percentages, and per-process I/O.
package model

import (
	"sort"
	"strings"
	"time"

	"github.com/bylee5/dbiotop/internal/limits"
	"github.com/bylee5/dbiotop/internal/mysqlmon"
	"github.com/bylee5/dbiotop/internal/procfs"
	"github.com/bylee5/dbiotop/internal/sampler"
)

// ClockTicks is USER_HZ, 100 on every x86_64 and arm64 Linux kernel.
const ClockTicks = 100

const (
	sectorBytes = 512
	mib         = 1024 * 1024
)

// CPU is a breakdown in percent of total time.
type CPU struct {
	User   float64 `json:"user"`
	Sys    float64 `json:"sys"`
	IOWait float64 `json:"iowait"`
	Steal  float64 `json:"steal"`
	IRQ    float64 `json:"irq"`
	Idle   float64 `json:"idle"`
}

// TaskState is a /proc state letter (R, S, D, ...); JSON shows the letter.
type TaskState byte

// MarshalJSON renders the state as a one-letter string.
func (s TaskState) MarshalJSON() ([]byte, error) {
	if s == 0 {
		return []byte(`""`), nil
	}
	return []byte(`"` + string(rune(s)) + `"`), nil
}

// Device is one block device over the interval.
type Device struct {
	Name     string   `json:"name"`  // kernel name
	Label    string   `json:"label"` // dm name when there is one, else kernel name
	VolumeID string   `json:"volume_id,omitempty"`
	EBS      bool     `json:"ebs"`
	Kind     string   `json:"kind"`             // "disk", "part", "dm", "md", "instance"
	Parent   string   `json:"parent,omitempty"` // whole disk of a partition
	Slaves   []string `json:"slaves,omitempty"`
	Mounts   []string `json:"mounts,omitempty"`
	Tags     []string `json:"roles,omitempty"` // MySQL roles: data, binlog, redo, tmp, undo

	RIOPS    float64 `json:"r_s"`
	WIOPS    float64 `json:"w_s"`
	RMBps    float64 `json:"rmb_s"`
	WMBps    float64 `json:"wmb_s"`
	RAwait   float64 `json:"r_await_ms"`
	WAwait   float64 `json:"w_await_ms"`
	RAreqKB  float64 `json:"rareq_kb"` // average request size
	WAreqKB  float64 `json:"wareq_kb"`
	AquSz    float64 `json:"aqu_sz"` // average queue size
	Util     float64 `json:"util_pct"`
	InFlight uint64  `json:"in_flight"`

	Limit   limits.Limit `json:"limit"`
	IOPSPct float64      `json:"iops_pct"` // -1 when no limit
	MBPct   float64      `json:"mb_pct"`   // -1 when no limit
}

// IOPS is reads + writes per second.
func (d Device) IOPS() float64 { return d.RIOPS + d.WIOPS }

// MBps is read + write MiB per second.
func (d Device) MBps() float64 { return d.RMBps + d.WMBps }

// MaxPct is the higher of the two limit percentages, -1 when no limit.
func (d Device) MaxPct() float64 {
	if d.IOPSPct > d.MBPct {
		return d.IOPSPct
	}
	return d.MBPct
}

// Proc is one process over the interval.
type Proc struct {
	PID        int       `json:"pid"`
	PPID       int       `json:"ppid"`
	User       string    `json:"user"`
	State      TaskState `json:"state"`
	Comm       string    `json:"comm"`
	Cmdline    string    `json:"cmdline"`
	ReadBps    float64   `json:"read_bps"`  // bytes/s fetched from storage
	WriteBps   float64   `json:"write_bps"` // bytes/s sent (or dirtied) towards storage
	RCharBps   float64   `json:"rchar_bps"` // bytes/s via read syscalls incl. page cache
	WCharBps   float64   `json:"wchar_bps"`
	IOOK       bool      `json:"io_ok"`
	CPUPct     float64   `json:"cpu_pct"`      // of one core
	IODelayPct float64   `json:"io_delay_pct"` // time blocked on block I/O, needs delayacct
	New        bool      `json:"-"`            // first seen in this interval; rates are 0
}

// Thread is one thread of an expanded process (mysqld).
type Thread struct {
	PID        int       `json:"pid"`
	TID        int       `json:"tid"`
	Name       string    `json:"name"` // performance_schema name, else OS thread name
	OSName     string    `json:"os_name"`
	State      TaskState `json:"state"`
	ReadBps    float64   `json:"read_bps"`
	WriteBps   float64   `json:"write_bps"`
	IOOK       bool      `json:"io_ok"`
	CPUPct     float64   `json:"cpu_pct"`
	IODelayPct float64   `json:"io_delay_pct"`
	ConnID     int64     `json:"conn_id,omitempty"`
}

// Frame is everything one screen refresh shows.
type Frame struct {
	At       time.Time
	Interval float64 // seconds
	Host     string

	CPU          CPU
	PerCPU       []CPU
	NumCPU       int
	ProcsRunning uint64
	ProcsBlocked uint64
	Mem          procfs.MemInfo
	PSIAvail     bool
	PSISome      float64 // % of interval some task stalled on I/O
	PSIFull      float64 // % of interval all non-idle tasks stalled on I/O

	Devices  []Device
	Instance Device // aggregate of EBS volumes against the instance limit
	HasInst  bool

	Procs     []Proc
	Threads   []Thread
	DelayAcct bool
	IODenied  int // processes whose io file could not be read
	Errors    []string

	MySQL *mysqlmon.Frame
}

// Compute builds a frame from prev to cur. prev may be nil (first sample):
// then every rate is zero.
func Compute(prev, cur *sampler.Snapshot, lim *limits.Set, my *mysqlmon.Frame) *Frame {
	f := &Frame{At: cur.At, MySQL: my, Errors: cur.Errors}
	if cur.Static != nil {
		f.Host = cur.Static.Host
		f.DelayAcct = cur.Static.DelayAcct
	}
	f.NumCPU = cur.Stat.NumCPU()
	f.ProcsRunning = cur.Stat.ProcsRunning
	f.ProcsBlocked = cur.Stat.ProcsBlocked
	f.Mem = cur.Mem
	f.PSIAvail = cur.PSIIO.Available

	dt := 0.0
	if prev != nil {
		dt = cur.At.Sub(prev.At).Seconds()
	}
	f.Interval = dt
	if prev == nil || dt <= 0 {
		prev = cur
		dt = 0
	}

	f.CPU = cpuPct(prev.Stat.CPU, cur.Stat.CPU)
	for i, c := range cur.Stat.PerCPU {
		var p procfs.CPUTimes
		if i < len(prev.Stat.PerCPU) {
			p = prev.Stat.PerCPU[i]
		} else {
			p = c
		}
		f.PerCPU = append(f.PerCPU, cpuPct(p, c))
	}
	if dt > 0 && f.PSIAvail {
		us := dt * 1e6
		f.PSISome = clampPct(100 * float64(delta(prev.PSIIO.Some.Total, cur.PSIIO.Some.Total)) / us)
		f.PSIFull = clampPct(100 * float64(delta(prev.PSIIO.Full.Total, cur.PSIIO.Full.Total)) / us)
	}

	f.Devices = devices(prev, cur, dt, lim, my)
	f.Instance, f.HasInst = instance(f.Devices, lim)
	f.Procs, f.IODenied = procs(prev, cur, dt)
	f.Threads = threads(prev, cur, dt, my)
	return f
}

func delta(a, b uint64) uint64 {
	if b < a {
		return 0 // counter reset
	}
	return b - a
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func cpuPct(a, b procfs.CPUTimes) CPU {
	tot := float64(delta(a.Total(), b.Total()))
	if tot == 0 {
		return CPU{Idle: 100}
	}
	p := func(x, y uint64) float64 { return 100 * float64(delta(x, y)) / tot }
	return CPU{
		User:   p(a.User+a.Nice, b.User+b.Nice),
		Sys:    p(a.System, b.System),
		IOWait: p(a.IOWait, b.IOWait),
		Steal:  p(a.Steal, b.Steal),
		IRQ:    p(a.IRQ+a.SoftIRQ, b.IRQ+b.SoftIRQ),
		Idle:   p(a.Idle, b.Idle),
	}
}

// skipDevice hides pseudo devices that never matter here.
func skipDevice(name string) bool {
	for _, p := range []string{"loop", "ram", "zram", "sr", "fd", "nbd"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func devices(prev, cur *sampler.Snapshot, dt float64, lim *limits.Set, my *mysqlmon.Frame) []Device {
	var blk map[string]procfs.BlockDev
	var mounts []procfs.Mount
	if cur.Static != nil {
		blk, mounts = cur.Static.BlockDevs, cur.Static.Mounts
	}
	parent := map[string]string{}
	for _, b := range blk {
		for _, p := range b.Partitions {
			parent[p] = b.Name
		}
	}
	// Show where each filesystem is mounted; bind mounts of a subtree
	// (containers, /var/lib/mysql binds) only when nothing else is there.
	mountsByKey, bindsByKey := map[string][]string{}, map[string][]string{}
	for _, m := range mounts {
		if m.Root == "/" || m.Root == "" {
			mountsByKey[m.DevKey] = append(mountsByKey[m.DevKey], m.MountPoint)
		} else {
			bindsByKey[m.DevKey] = append(bindsByKey[m.DevKey], m.MountPoint)
		}
	}
	for k, v := range bindsByKey {
		if len(mountsByKey[k]) == 0 {
			mountsByKey[k] = v
		}
	}

	byName := map[string]*Device{}
	var out []*Device
	for name, c := range cur.Disks {
		if skipDevice(name) {
			continue
		}
		p, ok := prev.Disks[name]
		if !ok {
			p = c
		}
		d := &Device{Name: name, Label: name, Kind: "disk", Mounts: mountsByKey[c.DevKey()]}
		if b, ok := blk[name]; ok {
			d.VolumeID = b.VolumeID
			d.EBS = b.IsEBS()
			d.Slaves = b.Slaves
			if b.DMName != "" {
				d.Label, d.Kind = b.DMName, "dm"
			} else if strings.HasPrefix(name, "md") {
				d.Kind = "md"
			}
		} else if pa, ok := parent[name]; ok {
			d.Kind, d.Parent = "part", pa
		} else if blk != nil {
			continue // neither a disk nor a known partition
		}
		fillIOStat(d, p, c, dt)
		byName[name] = d
		out = append(out, d)
	}

	// Tag the devices holding MySQL directories, then push each tag down
	// to the physical volume (partition -> disk, dm/md -> slaves).
	myMounts := mounts
	if len(cur.MySQLDMounts) > 0 {
		myMounts = cur.MySQLDMounts
	}
	if my != nil && len(my.Paths) > 0 && len(myMounts) > 0 {
		keyToName := map[string]string{}
		for name, c := range cur.Disks {
			keyToName[c.DevKey()] = name
		}
		for _, role := range []string{"data", "redo", "binlog", "undo", "tmp"} {
			path, ok := my.Paths[role]
			if !ok {
				continue
			}
			m, ok := procfs.MountFor(myMounts, path)
			if !ok {
				continue
			}
			tagDown(byName, keyToName[m.DevKey], role, 0)
		}
	}

	for _, d := range out {
		d.IOPSPct, d.MBPct = -1, -1
		if l, ok := lim.Lookup(d.Name, d.Label, d.VolumeID); ok {
			d.Limit = l
			if l.IOPS > 0 {
				d.IOPSPct = 100 * d.IOPS() / l.IOPS
			}
			if l.MBps > 0 {
				d.MBPct = 100 * d.MBps() / l.MBps
			}
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	res := make([]Device, len(out))
	for i, d := range out {
		res[i] = *d
	}
	return res
}

func tagDown(byName map[string]*Device, name, role string, depth int) {
	d, ok := byName[name]
	if !ok || depth > 4 {
		return
	}
	for _, t := range d.Tags {
		if t == role {
			return
		}
	}
	d.Tags = append(d.Tags, role)
	if d.Parent != "" {
		tagDown(byName, d.Parent, role, depth+1)
	}
	for _, s := range d.Slaves {
		tagDown(byName, s, role, depth+1)
		if pa, ok := byName[s]; ok && pa.Parent != "" {
			tagDown(byName, pa.Parent, role, depth+1)
		}
	}
}

// fillIOStat computes iostat -x fields the way sysstat does.
func fillIOStat(d *Device, p, c procfs.DiskStat, dt float64) {
	d.InFlight = c.InFlight
	if dt <= 0 {
		return
	}
	rIO := float64(delta(p.ReadIOs, c.ReadIOs))
	wIO := float64(delta(p.WriteIOs, c.WriteIOs))
	rSec := float64(delta(p.ReadSectors, c.ReadSectors))
	wSec := float64(delta(p.WriteSectors, c.WriteSectors))
	d.RIOPS = rIO / dt
	d.WIOPS = wIO / dt
	d.RMBps = rSec * sectorBytes / mib / dt
	d.WMBps = wSec * sectorBytes / mib / dt
	if rIO > 0 {
		d.RAwait = float64(delta(p.ReadTicks, c.ReadTicks)) / rIO
		d.RAreqKB = rSec * sectorBytes / 1024 / rIO
	}
	if wIO > 0 {
		d.WAwait = float64(delta(p.WriteTicks, c.WriteTicks)) / wIO
		d.WAreqKB = wSec * sectorBytes / 1024 / wIO
	}
	ms := dt * 1000
	d.AquSz = float64(delta(p.TimeInQueue, c.TimeInQueue)) / ms
	d.Util = clampPct(100 * float64(delta(p.IOTicks, c.IOTicks)) / ms)
}

// instance sums the physical EBS volumes (or, off AWS, every physical
// disk) and compares them with the instance limit.
func instance(devs []Device, lim *limits.Set) (Device, bool) {
	if lim == nil || lim.Instance.IsZero() {
		return Device{}, false
	}
	anyEBS := false
	for _, d := range devs {
		if d.EBS && d.Kind == "disk" {
			anyEBS = true
		}
	}
	agg := Device{Name: "instance", Label: "[instance]", Kind: "instance", Limit: lim.Instance, IOPSPct: -1, MBPct: -1}
	for _, d := range devs {
		if d.Kind != "disk" || (anyEBS && !d.EBS) {
			continue
		}
		agg.RIOPS += d.RIOPS
		agg.WIOPS += d.WIOPS
		agg.RMBps += d.RMBps
		agg.WMBps += d.WMBps
	}
	if lim.Instance.IOPS > 0 {
		agg.IOPSPct = 100 * agg.IOPS() / lim.Instance.IOPS
	}
	if lim.Instance.MBps > 0 {
		agg.MBPct = 100 * agg.MBps() / lim.Instance.MBps
	}
	return agg, true
}

func procs(prev, cur *sampler.Snapshot, dt float64) ([]Proc, int) {
	out := make([]Proc, 0, len(cur.Procs))
	denied := 0
	for pid, c := range cur.Procs {
		p := Proc{
			PID: pid, PPID: c.Stat.PPID, User: c.User, State: TaskState(c.Stat.State),
			Comm: c.Stat.Comm, Cmdline: c.Cmdline, IOOK: c.IOOK,
		}
		if !c.IOOK {
			denied++
		}
		o, ok := prev.Procs[pid]
		if !ok || o.Stat.StartTime != c.Stat.StartTime {
			p.New = prev != cur
		} else if dt > 0 {
			p.CPUPct = 100 * float64(delta(o.Stat.UTime+o.Stat.STime, c.Stat.UTime+c.Stat.STime)) / ClockTicks / dt
			p.IODelayPct = clampPct(100 * float64(delta(o.Stat.BlkIO, c.Stat.BlkIO)) / ClockTicks / dt)
			if c.IOOK && o.IOOK {
				p.ReadBps = float64(delta(o.IO.ReadBytes, c.IO.ReadBytes)) / dt
				p.WriteBps = float64(delta(o.IO.WriteBytes, c.IO.WriteBytes)) / dt
				p.RCharBps = float64(delta(o.IO.RChar, c.IO.RChar)) / dt
				p.WCharBps = float64(delta(o.IO.WChar, c.IO.WChar)) / dt
			}
		}
		out = append(out, p)
	}
	return out, denied
}

func threads(prev, cur *sampler.Snapshot, dt float64, my *mysqlmon.Frame) []Thread {
	var out []Thread
	for pid, ts := range cur.Threads {
		old := map[int]sampler.ThreadSample{}
		if pp, ok := prev.Procs[pid]; ok && pp.Stat.StartTime == cur.Procs[pid].Stat.StartTime {
			for _, t := range prev.Threads[pid] {
				old[t.TID] = t
			}
		}
		for _, c := range ts {
			t := Thread{PID: pid, TID: c.TID, OSName: c.Stat.Comm, Name: c.Stat.Comm, State: TaskState(c.Stat.State), IOOK: c.IOOK}
			if my != nil {
				if ps, ok := my.OSThreads[c.TID]; ok {
					t.Name, t.ConnID = ps.Name, ps.ConnID
				}
			}
			if o, ok := old[c.TID]; ok && o.Stat.StartTime == c.Stat.StartTime && dt > 0 {
				t.CPUPct = 100 * float64(delta(o.Stat.UTime+o.Stat.STime, c.Stat.UTime+c.Stat.STime)) / ClockTicks / dt
				t.IODelayPct = clampPct(100 * float64(delta(o.Stat.BlkIO, c.Stat.BlkIO)) / ClockTicks / dt)
				if c.IOOK && o.IOOK {
					t.ReadBps = float64(delta(o.IO.ReadBytes, c.IO.ReadBytes)) / dt
					t.WriteBps = float64(delta(o.IO.WriteBytes, c.IO.WriteBytes)) / dt
				}
			}
			out = append(out, t)
		}
	}
	return out
}

// ThreadsByConn indexes thread I/O by MySQL connection id.
func (f *Frame) ThreadsByConn() map[int64]Thread {
	out := map[int64]Thread{}
	for _, t := range f.Threads {
		if t.ConnID > 0 {
			out[t.ConnID] = t
		}
	}
	return out
}

// DeviceByTag returns the first physical disk carrying a MySQL role tag.
func (f *Frame) DeviceByTag(tag string) (Device, bool) {
	for _, kind := range []string{"disk", "dm", "md", "part"} {
		for _, d := range f.Devices {
			if d.Kind != kind {
				continue
			}
			for _, t := range d.Tags {
				if t == tag {
					return d, true
				}
			}
		}
	}
	return Device{}, false
}
