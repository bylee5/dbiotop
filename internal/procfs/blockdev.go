package procfs

import (
	"os"
	"strings"
)

// BlockDev describes a whole disk under /sys/block.
type BlockDev struct {
	Name       string
	Model      string   // e.g. "Amazon Elastic Block Store"
	Serial     string   // raw serial, e.g. "vol0123456789abcdef0"
	VolumeID   string   // "vol-0123456789abcdef0" for EBS, else ""
	DMName     string   // device-mapper name for dm-*, e.g. "vg-data"
	Slaves     []string // underlying devices for dm/md
	Partitions []string
	Rotational bool
}

// IsEBS reports whether the device is an EBS volume (NVMe or Xen).
func (b BlockDev) IsEBS() bool {
	return b.VolumeID != "" || strings.Contains(b.Model, "Elastic Block Store")
}

// ReadBlockDevs lists whole disks in /sys/block keyed by kernel name.
// Errors on individual attributes are ignored: they are optional.
func (fs FS) ReadBlockDevs() (map[string]BlockDev, error) {
	entries, err := os.ReadDir(fs.sys("block"))
	if err != nil {
		return nil, err
	}
	out := make(map[string]BlockDev, len(entries))
	for _, e := range entries {
		name := e.Name()
		b := BlockDev{Name: strings.ReplaceAll(name, "!", "/")}
		b.Model = readTrim(fs.sys("block", name, "device", "model"))
		b.Serial = readTrim(fs.sys("block", name, "device", "serial"))
		b.VolumeID = EBSVolumeID(b.Serial)
		b.DMName = readTrim(fs.sys("block", name, "dm", "name"))
		b.Rotational = readTrim(fs.sys("block", name, "queue", "rotational")) == "1"
		if sl, err := os.ReadDir(fs.sys("block", name, "slaves")); err == nil {
			for _, s := range sl {
				b.Slaves = append(b.Slaves, s.Name())
			}
		}
		if sub, err := os.ReadDir(fs.sys("block", name)); err == nil {
			for _, s := range sub {
				if _, err := os.Stat(fs.sys("block", name, s.Name(), "partition")); err == nil {
					b.Partitions = append(b.Partitions, s.Name())
				}
			}
		}
		out[b.Name] = b
	}
	return out, nil
}

// EBSVolumeID turns an NVMe EBS serial ("vol0abc...") into "vol-0abc...".
func EBSVolumeID(serial string) string {
	s := strings.TrimSpace(serial)
	if strings.HasPrefix(s, "vol-") {
		return s
	}
	if strings.HasPrefix(s, "vol") && len(s) > 3 {
		return "vol-" + s[3:]
	}
	return ""
}
