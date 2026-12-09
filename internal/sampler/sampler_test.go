package sampler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bylee5/dbiotop/internal/procfs"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const statLine = "%d (%s) %s 1 1 1 0 -1 0 0 0 0 0 10 5 0 0 20 0 1 0 100 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 3 0 0"

// fakeRoot builds a tiny /proc + /sys: one EBS disk, a mysqld with two
// threads, a process without an io file (as if permission was denied).
func fakeRoot(t *testing.T) procfs.FS {
	root := t.TempDir()
	proc, sys := filepath.Join(root, "proc"), filepath.Join(root, "sys")
	write(t, filepath.Join(proc, "stat"), "cpu  10 0 5 80 5 0 0 0 0 0\ncpu0 10 0 5 80 5 0 0 0 0 0\nprocs_running 2\nprocs_blocked 1\n")
	write(t, filepath.Join(proc, "meminfo"), "MemTotal: 1024 kB\nDirty: 8 kB\n")
	write(t, filepath.Join(proc, "diskstats"), " 259 0 nvme1n1 1 0 8 1 2 0 16 2 0 3 3\n   7 0 loop0 0 0 0 0 0 0 0 0 0 0 0\n")
	write(t, filepath.Join(proc, "self/mountinfo"), "40 1 259:0 / /var/lib/mysql rw - xfs /dev/nvme1n1 rw\n")
	write(t, filepath.Join(proc, "sys/kernel/hostname"), "db01\n")
	write(t, filepath.Join(proc, "sys/kernel/task_delayacct"), "1\n")

	io := "rchar: 1\nwchar: 2\nsyscr: 0\nsyscw: 0\nread_bytes: 4096\nwrite_bytes: 8192\ncancelled_write_bytes: 0\n"
	write(t, filepath.Join(proc, "100/stat"), sprintf(statLine, 100, "mysqld", "D"))
	write(t, filepath.Join(proc, "100/io"), io)
	write(t, filepath.Join(proc, "100/status"), "Name: mysqld\nUid:\t999\t999\t999\t999\n")
	write(t, filepath.Join(proc, "100/mountinfo"), "60 1 259:0 /volumes/db /var/lib/mysql rw - xfs /dev/nvme1n1 rw\n")
	write(t, filepath.Join(proc, "100/cmdline"), "/usr/sbin/mysqld\x00--defaults-file=/etc/my.cnf\x00")
	for _, tid := range []int{100, 101} {
		dir := filepath.Join(proc, "100/task", itoa(tid))
		write(t, filepath.Join(dir, "stat"), sprintf(statLine, tid, "ib_io_wr-1", "S"))
		write(t, filepath.Join(dir, "io"), io)
	}
	write(t, filepath.Join(proc, "200/stat"), sprintf(statLine, 200, "kworker/0:1", "S"))
	write(t, filepath.Join(proc, "200/status"), "Uid:\t0\t0\t0\t0\n")

	write(t, filepath.Join(sys, "block/nvme1n1/device/model"), "Amazon Elastic Block Store\n")
	write(t, filepath.Join(sys, "block/nvme1n1/device/serial"), "vol0abc\n")
	return procfs.FS{Proc: proc, Sys: sys}
}

func TestCollect(t *testing.T) {
	c := New(fakeRoot(t))
	s := c.Collect()
	if len(s.Errors) > 0 {
		t.Errorf("errors: %v", s.Errors)
	}
	if s.Static.Host != "db01" || !s.Static.DelayAcct || s.Static.BlockDevs["nvme1n1"].VolumeID != "vol-0abc" {
		t.Errorf("static %+v", s.Static)
	}
	if s.Stat.ProcsBlocked != 1 || s.Mem.Dirty != 8192 || len(s.Disks) != 2 {
		t.Errorf("system: %+v %+v disks %d", s.Stat, s.Mem, len(s.Disks))
	}
	m := s.Procs[100]
	if !m.IOOK || m.IO.WriteBytes != 8192 || m.Stat.State != 'D' || m.Stat.BlkIO != 3 || m.Cmdline != "/usr/sbin/mysqld --defaults-file=/etc/my.cnf" {
		t.Errorf("mysqld sample %+v", m)
	}
	if k := s.Procs[200]; k.IOOK || k.Cmdline != "" {
		t.Errorf("kworker sample %+v", k)
	}
	if th := s.Threads[100]; len(th) != 2 || th[0].Stat.Comm != "ib_io_wr-1" || !th[0].IOOK {
		t.Errorf("threads %+v", th)
	}
	if len(s.MySQLDMounts) != 1 || s.MySQLDMounts[0].Root != "/volumes/db" {
		t.Errorf("mysqld mounts %+v", s.MySQLDMounts)
	}
	if _, ok := s.Threads[200]; ok {
		t.Error("only mysqld threads are expanded")
	}
	// Second collection reuses the per-process cache.
	if s2 := c.Collect(); s2.Procs[100].Cmdline != m.Cmdline {
		t.Error("cache lost cmdline")
	}
}
