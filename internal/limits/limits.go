// Package limits holds the manually configured IOPS / throughput limits
// that utilisation percentages are computed against.
package limits

import (
	"fmt"
	"strconv"
	"strings"
)

// Limit is a ceiling for a device or the instance. Zero means "not set".
type Limit struct {
	IOPS float64 `json:"iops,omitempty"` // operations per second (read + write)
	MBps float64 `json:"mbps,omitempty"` // MiB per second (read + write), as AWS quotes EBS throughput
}

// IsZero reports whether neither ceiling is set.
func (l Limit) IsZero() bool { return l.IOPS == 0 && l.MBps == 0 }

func (l Limit) String() string {
	var parts []string
	if l.IOPS > 0 {
		parts = append(parts, "iops:"+strconv.FormatFloat(l.IOPS, 'f', -1, 64))
	}
	if l.MBps > 0 {
		parts = append(parts, "mbps:"+strconv.FormatFloat(l.MBps, 'f', -1, 64))
	}
	return strings.Join(parts, ",")
}

// Set is every configured limit.
type Set struct {
	// Devices is keyed by kernel name (nvme1n1), dm name (vg-data) or
	// EBS volume id (vol-0123...).
	Devices  map[string]Limit
	Instance Limit
}

// NewSet returns an empty set.
func NewSet() *Set { return &Set{Devices: map[string]Limit{}} }

// Lookup finds the limit for a device by any of its names.
func (s *Set) Lookup(names ...string) (Limit, bool) {
	if s == nil {
		return Limit{}, false
	}
	for _, n := range names {
		if n == "" {
			continue
		}
		if l, ok := s.Devices[n]; ok {
			return l, true
		}
	}
	return Limit{}, false
}

// ParseLimit parses "iops:16000,mbps:1000" (either part optional).
// "mibps" and "tput" are accepted as aliases of "mbps".
func ParseLimit(spec string) (Limit, error) {
	var l Limit
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return l, fmt.Errorf("empty limit")
	}
	for _, part := range strings.Split(spec, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), ":")
		if !ok {
			k, v, ok = strings.Cut(strings.TrimSpace(part), "=")
		}
		if !ok {
			return l, fmt.Errorf("bad limit %q: want key:value", part)
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || n < 0 {
			return l, fmt.Errorf("bad number in %q", part)
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "iops":
			l.IOPS = n
		case "mbps", "mibps", "tput", "throughput":
			l.MBps = n
		default:
			return l, fmt.Errorf("unknown limit key %q (use iops, mbps)", k)
		}
	}
	return l, nil
}

// AddDeviceFlag parses "nvme1n1=iops:16000,mbps:1000" into the set.
func (s *Set) AddDeviceFlag(arg string) error {
	dev, spec, ok := strings.Cut(arg, "=")
	if !ok || strings.TrimSpace(dev) == "" {
		return fmt.Errorf("bad --limit %q: want DEVICE=iops:N,mbps:N", arg)
	}
	l, err := ParseLimit(spec)
	if err != nil {
		return fmt.Errorf("--limit %s: %w", dev, err)
	}
	s.Devices[strings.TrimPrefix(strings.TrimSpace(dev), "/dev/")] = l
	return nil
}
