package mysqlmon

import "testing"

func TestParseCheckpointAge(t *testing.T) {
	text := `---
LOG
---
Log sequence number          1200000
Log buffer assigned up to    1200000
Log flushed up to            1199000
Last checkpoint at           1000000
`
	if got := ParseCheckpointAge(text); got != 200000 {
		t.Errorf("age %v", got)
	}
	if got := ParseCheckpointAge("nothing here"); got != -1 {
		t.Errorf("missing lines should give -1, got %v", got)
	}
}

func TestMySQLPaths(t *testing.T) {
	p := mysqlPaths(map[string]string{
		"datadir":                   "/var/lib/mysql/",
		"log_bin":                   "ON",
		"log_bin_basename":          "/binlog/mysql-bin",
		"innodb_log_group_home_dir": "./",
		"tmpdir":                    "/tmp:/mnt/tmp2",
		"innodb_undo_directory":     "undo",
	})
	want := map[string]string{"data": "/var/lib/mysql", "binlog": "/binlog", "redo": "/var/lib/mysql", "tmp": "/tmp", "undo": "/var/lib/mysql/undo"}
	for k, v := range want {
		if p[k] != v {
			t.Errorf("%s = %q, want %q", k, p[k], v)
		}
	}
	if _, ok := mysqlPaths(map[string]string{"datadir": "/d", "log_bin": "OFF", "log_bin_basename": "/x/b"})["binlog"]; ok {
		t.Error("binlog path must be skipped when log_bin is OFF")
	}
}

func TestConfigAddr(t *testing.T) {
	if a := (Config{Socket: "/s.sock", Host: "h", Port: 1}).Addr(); a != "/s.sock" {
		t.Errorf("socket addr %q", a)
	}
	if a := (Config{Host: "db", Port: 3307}).Addr(); a != "db:3307" {
		t.Errorf("tcp addr %q", a)
	}
}
