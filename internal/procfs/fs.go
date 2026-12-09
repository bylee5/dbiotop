// Package procfs reads the Linux /proc and /sys files dbiotop needs.
// Every path is resolved under FS.Proc / FS.Sys so tests can point the
// parsers at fixtures captured from a real host.
package procfs

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// FS locates the proc and sys mounts.
type FS struct {
	Proc string // usually /proc
	Sys  string // usually /sys
}

// Default returns the live system mounts.
func Default() FS { return FS{Proc: "/proc", Sys: "/sys"} }

func (fs FS) proc(parts ...string) string {
	return filepath.Join(append([]string{fs.Proc}, parts...)...)
}

func (fs FS) sys(parts ...string) string {
	return filepath.Join(append([]string{fs.Sys}, parts...)...)
}

// readTrim returns the trimmed contents of a small file, or "" on error.
func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func parseU64(s string) uint64 {
	v, _ := strconv.ParseUint(s, 10, 64)
	return v
}

// keyValueLines parses "Key:   123 kB" style files (meminfo, status).
func keyValueLines(data []byte, fn func(key, val string)) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := sc.Text()
		i := strings.IndexByte(line, ':')
		if i < 0 {
			continue
		}
		fn(strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:]))
	}
}
