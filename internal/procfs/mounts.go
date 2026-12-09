package procfs

import (
	"bufio"
	"bytes"
	"os"
	"strconv"
	"strings"
)

// Mount is one line of /proc/self/mountinfo.
type Mount struct {
	DevKey     string // "major:minor"
	Root       string // path inside the filesystem; "/" unless a bind mount
	MountPoint string
	FSType     string
	Source     string
}

// ReadMounts parses /proc/self/mountinfo.
func (fs FS) ReadMounts() ([]Mount, error) { return fs.ReadMountsOf(0) }

// ReadMountsOf parses /proc/<pid>/mountinfo, the mount namespace of pid
// (pid <= 0 means our own). mysqld may run in a container or with a
// private /tmp, so its paths must be resolved in its own namespace.
func (fs FS) ReadMountsOf(pid int) ([]Mount, error) {
	who := "self"
	if pid > 0 {
		who = strconv.Itoa(pid)
	}
	data, err := os.ReadFile(fs.proc(who, "mountinfo"))
	if err != nil {
		return nil, err
	}
	return ParseMountInfo(data), nil
}

// ParseMountInfo parses mountinfo content. Format:
// 36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3 /dev/root rw,errors=continue
func ParseMountInfo(data []byte) []Mount {
	var out []Mount
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 7 {
			continue
		}
		m := Mount{DevKey: f[2], Root: unescapeOctal(f[3]), MountPoint: unescapeOctal(f[4])}
		for i := 6; i < len(f); i++ {
			if f[i] == "-" {
				if i+1 < len(f) {
					m.FSType = f[i+1]
				}
				if i+2 < len(f) {
					m.Source = f[i+2]
				}
				break
			}
		}
		out = append(out, m)
	}
	return out
}

// unescapeOctal decodes \040 style escapes used for spaces in mount paths.
func unescapeOctal(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			o := s[i+1 : i+4]
			if o[0] >= '0' && o[0] <= '3' && o[1] >= '0' && o[1] <= '7' && o[2] >= '0' && o[2] <= '7' {
				b.WriteByte((o[0]-'0')<<6 | (o[1]-'0')<<3 | (o[2] - '0'))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// MountFor returns the mount whose mount point is the longest prefix of path.
func MountFor(mounts []Mount, path string) (Mount, bool) {
	var best Mount
	found := false
	for _, m := range mounts {
		mp := m.MountPoint
		if path == mp || mp == "/" || strings.HasPrefix(path, strings.TrimSuffix(mp, "/")+"/") {
			if !found || len(mp) > len(best.MountPoint) {
				best, found = m, true
			}
		}
	}
	return best, found
}
