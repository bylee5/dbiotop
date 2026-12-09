package procfs

import (
	"bufio"
	"bytes"
	"os"
	"strconv"
	"strings"
)

// CPUTimes are jiffies from a "cpu" line of /proc/stat.
type CPUTimes struct {
	User, Nice, System, Idle, IOWait, IRQ, SoftIRQ, Steal uint64
}

// Total is the sum of all fields (guest time is already inside User/Nice).
func (c CPUTimes) Total() uint64 {
	return c.User + c.Nice + c.System + c.Idle + c.IOWait + c.IRQ + c.SoftIRQ + c.Steal
}

// Stat holds the parts of /proc/stat dbiotop uses.
type Stat struct {
	CPU          CPUTimes   // aggregate "cpu" line
	PerCPU       []CPUTimes // cpu0, cpu1, ...
	ProcsRunning uint64
	ProcsBlocked uint64 // tasks in uninterruptible sleep (mostly I/O)
	Ctxt         uint64
}

// ReadStat parses /proc/stat.
func (fs FS) ReadStat() (Stat, error) {
	data, err := os.ReadFile(fs.proc("stat"))
	if err != nil {
		return Stat{}, err
	}
	return ParseStat(data), nil
}

// ParseStat parses /proc/stat content.
func ParseStat(data []byte) Stat {
	var s Stat
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024) // "intr" lines are long
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		switch {
		case f[0] == "cpu":
			s.CPU = parseCPU(f[1:])
		case strings.HasPrefix(f[0], "cpu"):
			s.PerCPU = append(s.PerCPU, parseCPU(f[1:]))
		case f[0] == "procs_running":
			s.ProcsRunning = parseU64(f[1])
		case f[0] == "procs_blocked":
			s.ProcsBlocked = parseU64(f[1])
		case f[0] == "ctxt":
			s.Ctxt = parseU64(f[1])
		}
	}
	return s
}

func parseCPU(f []string) CPUTimes {
	v := make([]uint64, 8)
	for i := 0; i < len(f) && i < 8; i++ {
		v[i] = parseU64(f[i])
	}
	return CPUTimes{v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7]}
}

// MemInfo holds selected /proc/meminfo values in bytes.
type MemInfo struct {
	MemTotal, MemAvailable, Cached, Dirty, Writeback uint64
}

// ReadMemInfo parses /proc/meminfo.
func (fs FS) ReadMemInfo() (MemInfo, error) {
	data, err := os.ReadFile(fs.proc("meminfo"))
	if err != nil {
		return MemInfo{}, err
	}
	return ParseMemInfo(data), nil
}

// ParseMemInfo parses meminfo content; values are converted from kB.
func ParseMemInfo(data []byte) MemInfo {
	var m MemInfo
	keyValueLines(data, func(k, v string) {
		f := strings.Fields(v)
		if len(f) == 0 {
			return
		}
		n := parseU64(f[0]) * 1024
		switch k {
		case "MemTotal":
			m.MemTotal = n
		case "MemAvailable":
			m.MemAvailable = n
		case "Cached":
			m.Cached = n
		case "Dirty":
			m.Dirty = n
		case "Writeback":
			m.Writeback = n
		}
	})
	return m
}

// PSILine is one "some"/"full" line of /proc/pressure/*.
type PSILine struct {
	Avg10, Avg60, Avg300 float64
	Total                uint64 // microseconds stalled, cumulative
}

// PSI is a /proc/pressure/<resource> file.
type PSI struct {
	Available  bool
	Some, Full PSILine
}

// ReadPSI reads /proc/pressure/<resource> ("io", "cpu", "memory").
// Available is false when the kernel has PSI disabled.
func (fs FS) ReadPSI(resource string) PSI {
	data, err := os.ReadFile(fs.proc("pressure", resource))
	if err != nil {
		return PSI{}
	}
	return ParsePSI(data)
}

// ParsePSI parses pressure file content.
func ParsePSI(data []byte) PSI {
	p := PSI{Available: true}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		var l PSILine
		for _, kv := range f[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			switch k {
			case "avg10":
				l.Avg10, _ = strconv.ParseFloat(v, 64)
			case "avg60":
				l.Avg60, _ = strconv.ParseFloat(v, 64)
			case "avg300":
				l.Avg300, _ = strconv.ParseFloat(v, 64)
			case "total":
				l.Total = parseU64(v)
			}
		}
		switch f[0] {
		case "some":
			p.Some = l
		case "full":
			p.Full = l
		}
	}
	return p
}

// ReadSysctl reads /proc/sys/<dotted.name>, e.g. "kernel.task_delayacct".
func (fs FS) ReadSysctl(name string) string {
	return readTrim(fs.proc(append([]string{"sys"}, strings.Split(name, ".")...)...))
}

// Hostname returns the kernel hostname.
func (fs FS) Hostname() string {
	return fs.ReadSysctl("kernel.hostname")
}

// NumCPU counts cpus from PerCPU, at least 1.
func (s Stat) NumCPU() int {
	if len(s.PerCPU) == 0 {
		return 1
	}
	return len(s.PerCPU)
}
