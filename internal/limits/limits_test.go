package limits

import "testing"

func TestParseLimit(t *testing.T) {
	l, err := ParseLimit("iops:16000, mbps:1000")
	if err != nil || l.IOPS != 16000 || l.MBps != 1000 {
		t.Fatalf("got %+v %v", l, err)
	}
	if l, err := ParseLimit("tput=125"); err != nil || l.MBps != 125 || l.IOPS != 0 {
		t.Errorf("alias: %+v %v", l, err)
	}
	for _, bad := range []string{"", "iops", "iops:x", "foo:1", "iops:-1"} {
		if _, err := ParseLimit(bad); err == nil {
			t.Errorf("ParseLimit(%q) should fail", bad)
		}
	}
	if s := (Limit{IOPS: 3000, MBps: 125}).String(); s != "iops:3000,mbps:125" {
		t.Errorf("String %q", s)
	}
}

func TestSet(t *testing.T) {
	s := NewSet()
	if err := s.AddDeviceFlag("/dev/nvme1n1=iops:3000"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddDeviceFlag("vol-0abc=mbps:125"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddDeviceFlag("nodevice"); err == nil {
		t.Error("want error without '='")
	}
	if l, ok := s.Lookup("dm-0", "", "nvme1n1"); !ok || l.IOPS != 3000 {
		t.Errorf("lookup by name: %+v %v", l, ok)
	}
	if l, ok := s.Lookup("nvme9n1", "vol-0abc"); !ok || l.MBps != 125 {
		t.Errorf("lookup by volume: %+v %v", l, ok)
	}
	var nilSet *Set
	if _, ok := nilSet.Lookup("x"); ok {
		t.Error("nil set lookup")
	}
}
