// Package config reads ~/.dbiotop.conf and MySQL option files (my.cnf).
package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"

	"github.com/bylee5/dbiotop/internal/limits"
)

// INI is section -> key -> value. Keys are stored as written (device
// names such as vol-0abc must survive); Get matches option names
// case-insensitively with '-' and '_' treated alike, as MySQL does.
type INI map[string]map[string]string

// ParseINI parses MySQL-style option files: [section], key=value, bare
// keys, '#' and ';' comments, optional quotes around values. !include
// directives are ignored.
func ParseINI(data string) INI {
	out := INI{}
	sec := ""
	sc := bufio.NewScanner(strings.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' || line[0] == '!' {
			continue
		}
		if line[0] == '[' {
			if i := strings.IndexByte(line, ']'); i > 0 {
				sec = strings.ToLower(strings.TrimSpace(line[1:i]))
			}
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		if out[sec] == nil {
			out[sec] = map[string]string{}
		}
		out[sec][k] = v
	}
	return out
}

// ReadINI reads and parses a file; a missing file yields an empty INI.
func ReadINI(path string) (INI, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return INI{}, nil
		}
		return nil, err
	}
	return ParseINI(string(b)), nil
}

// Get returns the first value found for key in the given sections.
func (in INI) Get(key string, sections ...string) (string, bool) {
	norm := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "-", "_") }
	want := norm(key)
	for _, s := range sections {
		if v, ok := in[s][key]; ok {
			return v, true
		}
		for k, v := range in[s] {
			if norm(k) == want {
				return v, true
			}
		}
	}
	return "", false
}

// HomePath joins the user's home directory and name.
func HomePath(name string) string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, name)
}

// File is ~/.dbiotop.conf:
//
//	[dbiotop]
//	interval = 1
//	mode = O
//
//	[limits]
//	nvme1n1 = iops:16000,mbps:1000
//	vol-0123456789abcdef0 = iops:3000,mbps:125
//	instance = iops:40000,mbps:1250
//
//	[mysql]
//	socket = /var/lib/mysql/mysql.sock
//	user = monitor
type File struct {
	INI INI
}

// LoadLimits adds the [limits] section to set.
func (f File) LoadLimits(set *limits.Set) error {
	for k, v := range f.INI["limits"] {
		if k == "instance" {
			l, err := limits.ParseLimit(v)
			if err != nil {
				return err
			}
			set.Instance = l
			continue
		}
		if err := set.AddDeviceFlag(k + "=" + v); err != nil {
			return err
		}
	}
	return nil
}
