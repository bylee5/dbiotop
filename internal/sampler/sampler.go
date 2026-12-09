// Package sampler takes raw snapshots of the kernel counters dbiotop shows.
// Snapshots carry cumulative counters only; package model turns two of
// them into rates.
package sampler

import (
	"os"
	"os/user"
	"strconv"
	"sync"
	"time"

	"github.com/bylee5/dbiotop/internal/procfs"
)

// ProcSample is one process at one instant.
type ProcSample struct {
	Stat    procfs.ProcStat
	IO      procfs.ProcIO
	IOOK    bool // false when /proc/pid/io could not be read
	User    string
	Cmdline string
}

// ThreadSample is one thread of an expanded process.
type ThreadSample struct {
	TID  int
	Stat procfs.ProcStat // Comm is the thread name
	IO   procfs.ProcIO
	IOOK bool
}

// Static is information that changes rarely and is refreshed slowly.
type Static struct {
	BlockDevs map[string]procfs.BlockDev
	Mounts    []procfs.Mount
	Host      string
	DelayAcct bool // kernel.task_delayacct=1
}

// Snapshot is a full sample.
type Snapshot struct {
	At      time.Time // monotonic
	Stat    procfs.Stat
	Mem     procfs.MemInfo
	PSIIO   procfs.PSI
	Disks   map[string]procfs.DiskStat
	Procs   map[int]ProcSample
	Threads map[int][]ThreadSample // pid -> threads, for expanded pids
	Static  *Static
	// MySQLDMounts is the mount table seen by mysqld (nil if no mysqld);
	// MySQL paths are resolved against it.
	MySQLDMounts []procfs.Mount
	Errors       []string
}

// Collector reads snapshots. It caches per-process strings and static data.
type Collector struct {
	FS procfs.FS
	// Expand reports whether a process's threads should be sampled.
	Expand func(ProcSample) bool

	mu        sync.Mutex
	static    *Static
	staticAt  time.Time
	procCache map[procKey]procInfo
	userByUID map[int]string

	mysqldKey    procKey
	mysqldMounts []procfs.Mount
	mysqldAt     time.Time
}

type procKey struct {
	pid   int
	start uint64
}

type procInfo struct {
	user    string
	cmdline string
}

// StaticTTL is how often block devices and mounts are re-read.
const StaticTTL = 30 * time.Second

// New returns a collector over fs that expands mysqld/mariadbd threads.
func New(fs procfs.FS) *Collector {
	return &Collector{
		FS:        fs,
		Expand:    func(p ProcSample) bool { return IsMySQLD(p.Stat.Comm) },
		procCache: map[procKey]procInfo{},
		userByUID: map[int]string{},
	}
}

// IsMySQLD reports whether comm names a MySQL/MariaDB server process.
func IsMySQLD(comm string) bool { return comm == "mysqld" || comm == "mariadbd" }

// Collect takes one snapshot.
func (c *Collector) Collect() *Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	s := &Snapshot{At: now, Procs: map[int]ProcSample{}, Threads: map[int][]ThreadSample{}}

	if c.static == nil || now.Sub(c.staticAt) > StaticTTL {
		c.static = c.readStatic(s)
		c.staticAt = now
	}
	s.Static = c.static

	var err error
	if s.Stat, err = c.FS.ReadStat(); err != nil {
		s.Errors = append(s.Errors, "stat: "+err.Error())
	}
	if s.Mem, err = c.FS.ReadMemInfo(); err != nil {
		s.Errors = append(s.Errors, "meminfo: "+err.Error())
	}
	s.PSIIO = c.FS.ReadPSI("io")
	disks, err := c.FS.ReadDiskStats()
	if err != nil {
		s.Errors = append(s.Errors, "diskstats: "+err.Error())
	}
	s.Disks = make(map[string]procfs.DiskStat, len(disks))
	for _, d := range disks {
		s.Disks[d.Name] = d
	}
	c.collectProcs(s)
	return s
}

func (c *Collector) readStatic(s *Snapshot) *Static {
	st := &Static{Host: c.FS.Hostname(), DelayAcct: c.FS.ReadSysctl("kernel.task_delayacct") == "1"}
	var err error
	if st.BlockDevs, err = c.FS.ReadBlockDevs(); err != nil {
		s.Errors = append(s.Errors, "sys/block: "+err.Error())
	}
	mounts, err := c.FS.ReadMounts()
	if err != nil {
		s.Errors = append(s.Errors, "mountinfo: "+err.Error())
	}
	// Containers bind-mount single files (/etc/hostname, /etc/resolv.conf);
	// they say nothing about where data lives, so keep directory mounts only.
	for _, m := range mounts {
		if fi, err := os.Stat(m.MountPoint); err == nil && !fi.IsDir() {
			continue
		}
		st.Mounts = append(st.Mounts, m)
	}
	return st
}

func (c *Collector) collectProcs(s *Snapshot) {
	pids, err := c.FS.ListPIDs()
	if err != nil {
		s.Errors = append(s.Errors, "proc: "+err.Error())
		return
	}
	seen := make(map[procKey]bool, len(pids))
	for _, pid := range pids {
		st, err := c.FS.ReadProcStat(pid, 0)
		if err != nil {
			continue // process exited
		}
		p := ProcSample{Stat: st}
		if io, err := c.FS.ReadProcIO(pid, 0); err == nil {
			p.IO, p.IOOK = io, true
		}
		key := procKey{pid, st.StartTime}
		seen[key] = true
		info, ok := c.procCache[key]
		if !ok {
			info = procInfo{user: c.lookupUser(c.FS.ReadUID(pid)), cmdline: c.FS.ReadCmdline(pid)}
			c.procCache[key] = info
		}
		p.User, p.Cmdline = info.user, info.cmdline
		s.Procs[pid] = p
		if c.Expand != nil && c.Expand(p) {
			s.Threads[pid] = c.collectThreads(pid)
		}
		if IsMySQLD(st.Comm) && s.MySQLDMounts == nil {
			if key != c.mysqldKey || s.At.Sub(c.mysqldAt) > StaticTTL {
				c.mysqldMounts, _ = c.FS.ReadMountsOf(pid)
				c.mysqldKey, c.mysqldAt = key, s.At
			}
			s.MySQLDMounts = c.mysqldMounts
		}
	}
	for k := range c.procCache {
		if !seen[k] {
			delete(c.procCache, k)
		}
	}
}

func (c *Collector) collectThreads(pid int) []ThreadSample {
	tids, err := c.FS.ListTIDs(pid)
	if err != nil {
		return nil
	}
	out := make([]ThreadSample, 0, len(tids))
	for _, tid := range tids {
		st, err := c.FS.ReadProcStat(pid, tid)
		if err != nil {
			continue
		}
		t := ThreadSample{TID: tid, Stat: st}
		if io, err := c.FS.ReadProcIO(pid, tid); err == nil {
			t.IO, t.IOOK = io, true
		}
		out = append(out, t)
	}
	return out
}

func (c *Collector) lookupUser(uid int) string {
	if uid < 0 {
		return "?"
	}
	if n, ok := c.userByUID[uid]; ok {
		return n
	}
	name := strconv.Itoa(uid)
	if u, err := user.LookupId(name); err == nil {
		name = u.Username
	}
	c.userByUID[uid] = name
	return name
}
