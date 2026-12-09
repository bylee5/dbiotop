package config

import (
	"testing"

	"github.com/bylee5/dbiotop/internal/limits"
)

func TestParseINI(t *testing.T) {
	in := ParseINI(`
# comment
!includedir /etc/my.cnf.d
[client]
user = monitor
password = "p#ss word"
socket=/var/lib/mysql/mysql.sock  # trailing
skip-ssl
[mysqld]
innodb-io-capacity = 2000
`)
	if v, _ := in.Get("user", "client"); v != "monitor" {
		t.Errorf("user %q", v)
	}
	if v, _ := in.Get("password", "client"); v != "p#ss word" {
		t.Errorf("quoted password %q", v)
	}
	if v, _ := in.Get("socket", "client"); v != "/var/lib/mysql/mysql.sock" {
		t.Errorf("socket %q", v)
	}
	if _, ok := in.Get("skip_ssl", "client"); !ok {
		t.Error("bare key")
	}
	if v, _ := in.Get("innodb_io_capacity", "mysqld"); v != "2000" {
		t.Errorf("dash normalisation %q", v)
	}
	if _, ok := in.Get("user", "mysql", "nope"); ok {
		t.Error("missing section")
	}
}

func TestLoadLimits(t *testing.T) {
	f := File{INI: ParseINI("[limits]\nnvme1n1 = iops:16000,mbps:1000\nvol-0abc = iops:3000\ninstance = iops:40000,mbps:1250\n")}
	s := limits.NewSet()
	if err := f.LoadLimits(s); err != nil {
		t.Fatal(err)
	}
	if s.Devices["nvme1n1"].MBps != 1000 || s.Devices["vol-0abc"].IOPS != 3000 || s.Instance.MBps != 1250 {
		t.Errorf("limits %+v", s)
	}
	bad := File{INI: ParseINI("[limits]\nnvme1n1 = fast\n")}
	if err := bad.LoadLimits(limits.NewSet()); err == nil {
		t.Error("want error")
	}
}
