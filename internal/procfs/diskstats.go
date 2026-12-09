package procfs

import (
	"bufio"
	"bytes"
	"os"
	"strconv"
	"strings"
)

// DiskStat is one line of /proc/diskstats. Tick fields are milliseconds.
// See Documentation/admin-guide/iostats.rst.
type DiskStat struct {
	Major, Minor int
	Name         string

	ReadIOs, ReadMerges, ReadSectors, ReadTicks     uint64
	WriteIOs, WriteMerges, WriteSectors, WriteTicks uint64
	InFlight, IOTicks, TimeInQueue                  uint64
	DiscardIOs, DiscardMerges, DiscardSectors       uint64
	DiscardTicks, FlushIOs, FlushTicks              uint64
}

// DevKey is "major:minor", the key mountinfo uses.
func (d DiskStat) DevKey() string {
	return strconv.Itoa(d.Major) + ":" + strconv.Itoa(d.Minor)
}

// ReadDiskStats parses /proc/diskstats.
func (fs FS) ReadDiskStats() ([]DiskStat, error) {
	data, err := os.ReadFile(fs.proc("diskstats"))
	if err != nil {
		return nil, err
	}
	return ParseDiskStats(data), nil
}

// ParseDiskStats parses diskstats content (11, 15 or 17 stat fields).
func ParseDiskStats(data []byte) []DiskStat {
	var out []DiskStat
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 14 {
			continue
		}
		var d DiskStat
		d.Major, _ = strconv.Atoi(f[0])
		d.Minor, _ = strconv.Atoi(f[1])
		d.Name = f[2]
		v := make([]uint64, 17)
		for i := 3; i < len(f) && i-3 < len(v); i++ {
			v[i-3] = parseU64(f[i])
		}
		d.ReadIOs, d.ReadMerges, d.ReadSectors, d.ReadTicks = v[0], v[1], v[2], v[3]
		d.WriteIOs, d.WriteMerges, d.WriteSectors, d.WriteTicks = v[4], v[5], v[6], v[7]
		d.InFlight, d.IOTicks, d.TimeInQueue = v[8], v[9], v[10]
		d.DiscardIOs, d.DiscardMerges, d.DiscardSectors, d.DiscardTicks = v[11], v[12], v[13], v[14]
		d.FlushIOs, d.FlushTicks = v[15], v[16]
		out = append(out, d)
	}
	return out
}
