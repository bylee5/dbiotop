package procfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseDiskStats(t *testing.T) {
	data := []byte(`
 259       0 nvme0n1 22811 33 1418978 7466 129066 47437 4497762 96520 0 84120 104946 0 0 0 0 4766 960
 259       1 nvme0n1p1 22701 33 1413858 7444 129065 47437 4497754 96520 0 84092 103964 0 0 0 0 0 0
 259       3 nvme1n1 100 0 800 50 2000 10 4096000 9000 3 1500 9100
   7       0 loop0 1 2 3
`)
	got := ParseDiskStats(data)
	if len(got) != 3 {
		t.Fatalf("got %d devices, want 3 (short loop0 line skipped)", len(got))
	}
	d := got[0]
	if d.Name != "nvme0n1" || d.Major != 259 || d.ReadIOs != 22811 || d.WriteSectors != 4497762 || d.IOTicks != 84120 || d.FlushTicks != 960 {
		t.Errorf("nvme0n1 parsed wrong: %+v", d)
	}
	if got[2].InFlight != 3 || got[2].TimeInQueue != 9100 || got[2].DevKey() != "259:3" {
		t.Errorf("11-field line parsed wrong: %+v", got[2])
	}
}

func TestParseProcStat(t *testing.T) {
	// comm with spaces and a ')' inside must not shift the fields.
	line := "1234 (my (od) d) D 1 1234 1234 0 -1 4194560 100 0 0 0 250 50 0 0 20 0 37 0 9876 1000000 500 18446744073709551615 1 1 0 0 0 0 0 4096 0 0 0 0 17 3 0 0 777 0 0"
	s, err := ParseProcStat([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	if s.PID != 1234 || s.Comm != "my (od) d" || s.State != 'D' || s.PPID != 1 {
		t.Errorf("header fields: %+v", s)
	}
	if s.UTime != 250 || s.STime != 50 || s.StartTime != 9876 || s.BlkIO != 777 {
		t.Errorf("counters: utime=%d stime=%d start=%d blkio=%d", s.UTime, s.STime, s.StartTime, s.BlkIO)
	}
	if _, err := ParseProcStat([]byte("garbage")); err == nil {
		t.Error("want error for malformed stat")
	}
}

func TestParseProcIO(t *testing.T) {
	p := ParseProcIO([]byte("rchar: 100\nwchar: 200\nsyscr: 3\nsyscw: 4\nread_bytes: 4096\nwrite_bytes: 8192\ncancelled_write_bytes: 512\n"))
	want := ProcIO{100, 200, 3, 4, 4096, 8192, 512}
	if p != want {
		t.Errorf("got %+v want %+v", p, want)
	}
}

func TestParseStat(t *testing.T) {
	s := ParseStat([]byte("cpu  100 5 50 800 40 1 2 3 0 0\ncpu0 50 2 25 400 20 0 1 1 0 0\ncpu1 50 3 25 400 20 1 1 2 0 0\nintr 1 2 3\nctxt 999\nprocs_running 4\nprocs_blocked 7\n"))
	if s.CPU.User != 100 || s.CPU.IOWait != 40 || s.CPU.Steal != 3 || s.CPU.Total() != 1001 {
		t.Errorf("cpu: %+v total %d", s.CPU, s.CPU.Total())
	}
	if s.NumCPU() != 2 || s.ProcsBlocked != 7 || s.ProcsRunning != 4 || s.Ctxt != 999 {
		t.Errorf("stat: %+v", s)
	}
}

func TestParseMemInfoAndPSI(t *testing.T) {
	m := ParseMemInfo([]byte("MemTotal:       1000 kB\nMemAvailable:    500 kB\nCached: 200 kB\nDirty:  10 kB\nWriteback: 2 kB\n"))
	if m.MemTotal != 1000*1024 || m.Dirty != 10*1024 || m.Writeback != 2048 {
		t.Errorf("meminfo: %+v", m)
	}
	p := ParsePSI([]byte("some avg10=12.50 avg60=3.00 avg300=1.00 total=123456\nfull avg10=4.00 avg60=1.00 avg300=0.50 total=6543\n"))
	if !p.Available || p.Some.Avg10 != 12.5 || p.Some.Total != 123456 || p.Full.Total != 6543 {
		t.Errorf("psi: %+v", p)
	}
}

func TestMountInfo(t *testing.T) {
	ms := ParseMountInfo([]byte(`22 1 259:1 / / rw,noatime shared:1 - xfs /dev/nvme0n1p1 rw
40 22 253:0 / /var/lib/mysql rw,noatime shared:5 - xfs /dev/mapper/vg-data rw
41 22 259:3 / /data\040dir rw - xfs /dev/nvme1n1 rw
`))
	if len(ms) != 3 || ms[1].FSType != "xfs" || ms[1].Source != "/dev/mapper/vg-data" {
		t.Fatalf("mounts: %+v", ms)
	}
	if ms[2].MountPoint != "/data dir" {
		t.Errorf("octal unescape: %q", ms[2].MountPoint)
	}
	for path, want := range map[string]string{
		"/var/lib/mysql":         "253:0",
		"/var/lib/mysql/binlogs": "253:0",
		"/var/lib/mysqlx":        "259:1", // not a path prefix match
		"/data dir/x":            "259:3",
		"/tmp":                   "259:1",
	} {
		m, ok := MountFor(ms, path)
		if !ok || m.DevKey != want {
			t.Errorf("MountFor(%q) = %v %v, want %s", path, m.DevKey, ok, want)
		}
	}
}

func TestEBSVolumeID(t *testing.T) {
	for in, want := range map[string]string{
		"vol0123456789abcdef0": "vol-0123456789abcdef0",
		"vol-0abc":             "vol-0abc",
		"AWS1234567890ABCDEF":  "",
		"":                     "",
	} {
		if got := EBSVolumeID(in); got != want {
			t.Errorf("EBSVolumeID(%q) = %q, want %q", in, got, want)
		}
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadBlockDevs(t *testing.T) {
	sys := t.TempDir()
	write(t, filepath.Join(sys, "block/nvme1n1/device/model"), "Amazon Elastic Block Store              \n")
	write(t, filepath.Join(sys, "block/nvme1n1/device/serial"), "vol0123456789abcdef0\n")
	write(t, filepath.Join(sys, "block/nvme1n1/queue/rotational"), "0\n")
	write(t, filepath.Join(sys, "block/nvme1n1/nvme1n1p1/partition"), "1\n")
	write(t, filepath.Join(sys, "block/dm-0/dm/name"), "vg-data\n")
	write(t, filepath.Join(sys, "block/dm-0/slaves/nvme1n1p1/dev"), "259:4\n")

	devs, err := FS{Sys: sys}.ReadBlockDevs()
	if err != nil {
		t.Fatal(err)
	}
	n := devs["nvme1n1"]
	if !n.IsEBS() || n.VolumeID != "vol-0123456789abcdef0" || len(n.Partitions) != 1 || n.Partitions[0] != "nvme1n1p1" {
		t.Errorf("nvme1n1: %+v", n)
	}
	dm := devs["dm-0"]
	if dm.DMName != "vg-data" || len(dm.Slaves) != 1 || dm.Slaves[0] != "nvme1n1p1" || dm.IsEBS() {
		t.Errorf("dm-0: %+v", dm)
	}
}

func TestMountInfoRoot(t *testing.T) {
	ms := ParseMountInfo([]byte("50 1 259:3 /var/lib/docker/x /etc/hostname rw - xfs /dev/nvme1n1 rw\n"))
	if ms[0].Root != "/var/lib/docker/x" || ms[0].MountPoint != "/etc/hostname" {
		t.Errorf("root %+v", ms[0])
	}
}
