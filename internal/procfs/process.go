package procfs

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
)

// ProcStat is the subset of /proc/[pid]/stat (or task/[tid]/stat) we use.
type ProcStat struct {
	PID       int
	Comm      string
	State     byte // R, S, D, Z, ...
	PPID      int
	UTime     uint64 // clock ticks
	STime     uint64
	StartTime uint64 // clock ticks since boot; with PID it identifies a process
	BlkIO     uint64 // delayacct_blkio_ticks; 0 unless task delay accounting is on
}

// ProcIO is /proc/[pid]/io. ReadBytes/WriteBytes are storage-layer bytes.
type ProcIO struct {
	RChar, WChar, SyscR, SyscW       uint64
	ReadBytes, WriteBytes, Cancelled uint64
}

// ErrNoAccess marks a file we could not read for permission reasons.
var ErrNoAccess = errors.New("permission denied")

// ListPIDs returns the numeric entries of /proc.
func (fs FS) ListPIDs() ([]int, error) {
	return listNumeric(fs.proc())
}

// ListTIDs returns the thread ids of pid.
func (fs FS) ListTIDs(pid int) ([]int, error) {
	return listNumeric(fs.proc(strconv.Itoa(pid), "task"))
}

func listNumeric(dir string) ([]int, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(names))
	for _, n := range names {
		if n == "" || n[0] < '0' || n[0] > '9' {
			continue
		}
		if id, err := strconv.Atoi(n); err == nil {
			out = append(out, id)
		}
	}
	return out, nil
}

func (fs FS) taskDir(pid, tid int) []string {
	if tid <= 0 {
		return []string{strconv.Itoa(pid)}
	}
	return []string{strconv.Itoa(pid), "task", strconv.Itoa(tid)}
}

// ReadProcStat reads /proc/pid/stat, or /proc/pid/task/tid/stat when tid > 0.
func (fs FS) ReadProcStat(pid, tid int) (ProcStat, error) {
	data, err := os.ReadFile(fs.proc(append(fs.taskDir(pid, tid), "stat")...))
	if err != nil {
		return ProcStat{}, err
	}
	return ParseProcStat(data)
}

// ParseProcStat parses a stat line. comm may contain spaces and ')' so we
// split at the last ')'.
func ParseProcStat(data []byte) (ProcStat, error) {
	var s ProcStat
	open := bytes.IndexByte(data, '(')
	close := bytes.LastIndexByte(data, ')')
	if open < 0 || close < open {
		return s, errors.New("malformed stat")
	}
	s.PID, _ = strconv.Atoi(strings.TrimSpace(string(data[:open])))
	s.Comm = string(data[open+1 : close])
	f := strings.Fields(string(data[close+1:]))
	// f[0] is field 3 (state); field N is f[N-3].
	get := func(n int) uint64 {
		if n-3 < len(f) {
			return parseU64(f[n-3])
		}
		return 0
	}
	if len(f) > 0 && len(f[0]) > 0 {
		s.State = f[0][0]
	}
	s.PPID = int(get(4))
	s.UTime = get(14)
	s.STime = get(15)
	s.StartTime = get(22)
	s.BlkIO = get(42)
	return s, nil
}

// ReadProcIO reads /proc/pid/io (or the task's). It needs ptrace access,
// i.e. root or CAP_SYS_PTRACE, for processes of other users.
func (fs FS) ReadProcIO(pid, tid int) (ProcIO, error) {
	data, err := os.ReadFile(fs.proc(append(fs.taskDir(pid, tid), "io")...))
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return ProcIO{}, ErrNoAccess
		}
		return ProcIO{}, err
	}
	return ParseProcIO(data), nil
}

// ParseProcIO parses io file content.
func ParseProcIO(data []byte) ProcIO {
	var p ProcIO
	keyValueLines(data, func(k, v string) {
		n := parseU64(v)
		switch k {
		case "rchar":
			p.RChar = n
		case "wchar":
			p.WChar = n
		case "syscr":
			p.SyscR = n
		case "syscw":
			p.SyscW = n
		case "read_bytes":
			p.ReadBytes = n
		case "write_bytes":
			p.WriteBytes = n
		case "cancelled_write_bytes":
			p.Cancelled = n
		}
	})
	return p
}

// ReadUID returns the real uid from /proc/pid/status, or -1.
func (fs FS) ReadUID(pid int) int {
	data, err := os.ReadFile(fs.proc(strconv.Itoa(pid), "status"))
	if err != nil {
		return -1
	}
	uid := -1
	keyValueLines(data, func(k, v string) {
		if k == "Uid" {
			if f := strings.Fields(v); len(f) > 0 {
				uid, _ = strconv.Atoi(f[0])
			}
		}
	})
	return uid
}

// ReadCmdline returns the command line with NULs turned into spaces.
func (fs FS) ReadCmdline(pid int) string {
	data, err := os.ReadFile(fs.proc(strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return ""
	}
	data = bytes.TrimRight(data, "\x00")
	return string(bytes.ReplaceAll(data, []byte{0}, []byte{' '}))
}

// ReadComm reads a thread's name from task/tid/comm.
func (fs FS) ReadComm(pid, tid int) string {
	return readTrim(fs.proc(append(fs.taskDir(pid, tid), "comm")...))
}
