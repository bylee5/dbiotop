// Command dbiotop shows device IOPS / throughput against configured limits,
// CPU, the processes and mysqld threads doing I/O, and InnoDB flushing
// state — for diagnosing I/O bottlenecks during MySQL restores.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/bylee5/dbiotop/internal/app"
	"github.com/bylee5/dbiotop/internal/config"
	"github.com/bylee5/dbiotop/internal/limits"
	"github.com/bylee5/dbiotop/internal/mysqlmon"
	"github.com/bylee5/dbiotop/internal/procfs"
	"github.com/bylee5/dbiotop/internal/sampler"
	"github.com/bylee5/dbiotop/internal/ui"
	"github.com/bylee5/dbiotop/internal/view"
)

var version = "0.1.0"

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, " ") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

type options struct {
	interval      float64
	mode          string
	batch         bool
	count         int
	jsonOut       bool
	top           int
	snapshot      bool
	width         int
	limitFlags    multiFlag
	instanceLimit string
	configPath    string

	noMySQL      bool
	host         string
	port         int
	user         string
	password     string
	passwordSet  bool
	askPass      bool
	socket       string
	defaultsFile string

	procRoot, sysRoot string
	showVersion       bool
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "dbiotop:", err)
		os.Exit(1)
	}
}

func parseFlags() *options {
	o := &options{}
	fs := flag.CommandLine
	fs.Float64Var(&o.interval, "i", 0, "refresh interval in seconds (default 1)")
	fs.StringVar(&o.mode, "m", "", "start mode: O overview, D devices, P processes, T threads, M mysql, C cpu")
	fs.BoolVar(&o.batch, "b", false, "batch mode: print TSV (or --json) instead of the TUI")
	fs.IntVar(&o.count, "c", 0, "batch mode: number of samples, 0 = until interrupted")
	fs.BoolVar(&o.jsonOut, "json", false, "batch mode: one JSON object per sample")
	fs.IntVar(&o.top, "top", 20, "batch mode: processes / threads / connections per sample")
	fs.BoolVar(&o.snapshot, "snapshot", false, "print the screen of -m once as plain text and exit (for pasting)")
	fs.IntVar(&o.width, "width", 0, "--snapshot: line width (default: terminal width or 160)")
	fs.Var(&o.limitFlags, "limit", "device limit DEV=iops:N,mbps:N (DEV = nvme1n1, dm name or vol-id); repeatable")
	fs.StringVar(&o.instanceLimit, "instance-limit", "", "instance EBS limit iops:N,mbps:N")
	fs.StringVar(&o.configPath, "config", "", "config file (default ~/.dbiotop.conf, or $DBIOTOP_CONFIG)")

	fs.BoolVar(&o.noMySQL, "no-mysql", false, "do not connect to MySQL")
	fs.StringVar(&o.host, "h", "", "MySQL host")
	fs.IntVar(&o.port, "P", 0, "MySQL port (default 3306)")
	fs.StringVar(&o.user, "u", "", "MySQL user (default: OS user)")
	fs.Func("p", "MySQL password (prefer MYSQL_PWD, --ask-pass or ~/.my.cnf)", func(s string) error {
		o.password, o.passwordSet = s, true
		return nil
	})
	fs.BoolVar(&o.askPass, "ask-pass", false, "prompt for the MySQL password")
	fs.StringVar(&o.socket, "S", "", "MySQL unix socket")
	fs.StringVar(&o.defaultsFile, "defaults-file", "", "MySQL option file (default ~/.my.cnf)")

	fs.StringVar(&o.procRoot, "proc", "/proc", "proc mount (for testing)")
	fs.StringVar(&o.sysRoot, "sys", "/sys", "sys mount (for testing)")
	fs.BoolVar(&o.showVersion, "version", false, "print version")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, `dbiotop %s — I/O bottleneck monitor for MySQL hosts

usage: dbiotop [options]

examples:
  sudo dbiotop --limit nvme1n1=iops:16000,mbps:1000 --instance-limit iops:40000,mbps:1250
  sudo dbiotop -S /var/lib/mysql/mysql.sock -u root --ask-pass -m M
  sudo dbiotop -b -c 600 --json > restore-io.jsonl

options:
`, version)
		fs.PrintDefaults()
	}
	fs.Parse(os.Args[1:])
	return o
}

func run() error {
	o := parseFlags()
	if o.showVersion {
		fmt.Println("dbiotop", version)
		return nil
	}

	cfgPath := o.configPath
	if cfgPath == "" {
		cfgPath = os.Getenv("DBIOTOP_CONFIG")
	}
	if cfgPath == "" {
		cfgPath = config.HomePath(".dbiotop.conf")
	}
	ini, err := config.ReadINI(cfgPath)
	if err != nil {
		return fmt.Errorf("config %s: %w", cfgPath, err)
	}
	cfg := config.File{INI: ini}

	lim := limits.NewSet()
	if err := cfg.LoadLimits(lim); err != nil {
		return fmt.Errorf("config %s: %w", cfgPath, err)
	}
	for _, f := range o.limitFlags {
		if err := lim.AddDeviceFlag(f); err != nil {
			return err
		}
	}
	if o.instanceLimit != "" {
		if lim.Instance, err = limits.ParseLimit(o.instanceLimit); err != nil {
			return fmt.Errorf("--instance-limit: %w", err)
		}
	}

	if o.interval == 0 {
		if v, ok := ini.Get("interval", "dbiotop"); ok {
			o.interval, _ = strconv.ParseFloat(v, 64)
		}
	}
	if o.interval <= 0 {
		o.interval = 1
	}
	if o.mode == "" {
		o.mode, _ = ini.Get("mode", "dbiotop")
	}
	mode := view.Overview
	if o.batch && !o.snapshot {
		mode = view.Devices
	}
	if o.mode != "" {
		m, ok := view.ParseMode(o.mode)
		if !ok {
			return fmt.Errorf("unknown mode %q", o.mode)
		}
		mode = m
	}

	var mon *mysqlmon.Monitor
	if !o.noMySQL {
		if v, _ := ini.Get("enabled", "mysql"); strings.EqualFold(v, "false") || v == "0" {
			o.noMySQL = true
		}
	}
	if !o.noMySQL {
		mc, err := mysqlConfig(o, ini)
		if err != nil {
			return err
		}
		mon = mysqlmon.New(mc)
	}

	fsys := procfs.FS{Proc: o.procRoot, Sys: o.sysRoot}
	if _, err := os.Stat(fsys.Proc + "/diskstats"); err != nil {
		return errors.New("cannot read " + fsys.Proc + "/diskstats: dbiotop runs on Linux")
	}
	loop := app.NewLoop(sampler.New(fsys), lim, mon, time.Duration(o.interval*float64(time.Second)))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go loop.Run(ctx)

	st := view.NewState(mode)
	if o.snapshot {
		return runSnapshot(ctx, loop, st, o)
	}
	if o.batch {
		return runBatch(ctx, loop, st, o)
	}
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("stdout is not a terminal; use -b for batch output")
	}
	return ui.Run(ctx, loop, st)
}

// mysqlConfig merges, lowest priority first: ~/.my.cnf (or
// --defaults-file) [client]/[mysql], ~/.dbiotop.conf [mysql], MYSQL_PWD,
// command-line flags.
func mysqlConfig(o *options, ini config.INI) (mysqlmon.Config, error) {
	c := mysqlmon.Config{}
	path := o.defaultsFile
	if path == "" {
		path = config.HomePath(".my.cnf")
	}
	mycnf, err := config.ReadINI(path)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	apply := func(in config.INI, secs ...string) {
		if v, ok := in.Get("host", secs...); ok {
			c.Host = v
		}
		if v, ok := in.Get("port", secs...); ok {
			c.Port, _ = strconv.Atoi(v)
		}
		if v, ok := in.Get("user", secs...); ok {
			c.User = v
		}
		if v, ok := in.Get("password", secs...); ok {
			c.Password = v
		}
		if v, ok := in.Get("socket", secs...); ok {
			c.Socket = v
		}
	}
	apply(mycnf, "client", "mysql")
	apply(ini, "mysql")
	if v, ok := os.LookupEnv("MYSQL_PWD"); ok {
		c.Password = v
	}
	if o.host != "" {
		c.Host, c.Socket = o.host, ""
	}
	if o.port != 0 {
		c.Port = o.port
	}
	if o.user != "" {
		c.User = o.user
	}
	if o.socket != "" {
		c.Socket = o.socket
	}
	if o.passwordSet {
		c.Password = o.password
	}
	if o.askPass {
		fmt.Fprint(os.Stderr, "MySQL password: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return c, err
		}
		c.Password = string(b)
	}
	if c.User == "" {
		if u, err := user.Current(); err == nil {
			c.User = u.Username
		}
	}
	if c.Port == 0 {
		c.Port = 3306
	}
	// Like the mysql client: "localhost" or nothing means the unix socket.
	if c.Socket == "" && (c.Host == "" || c.Host == "localhost") {
		for _, s := range []string{"/var/lib/mysql/mysql.sock", "/var/run/mysqld/mysqld.sock", "/tmp/mysql.sock"} {
			if _, err := os.Stat(s); err == nil {
				c.Socket = s
				break
			}
		}
	}
	if c.Socket == "" && c.Host == "" {
		c.Host = "127.0.0.1"
	}
	if c.Host == "localhost" && c.Socket == "" {
		c.Host = "127.0.0.1"
	}
	return c, nil
}
