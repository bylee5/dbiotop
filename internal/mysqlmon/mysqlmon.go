// Package mysqlmon polls a MySQL/MariaDB server for the InnoDB I/O signals
// that matter while restoring data: redo generation, checkpoint age,
// dirty pages, page flushing, and which connection threads are busy.
package mysqlmon

import (
	"context"
	"database/sql"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
)

// Config is how to reach the server.
type Config struct {
	Host     string
	Port     int
	Socket   string
	User     string
	Password string
}

// Addr describes the target for display.
func (c Config) Addr() string {
	if c.Socket != "" {
		return c.Socket
	}
	return c.Host + ":" + strconv.Itoa(c.Port)
}

func (c Config) dsn() string {
	mc := mysql.NewConfig()
	mc.User = c.User
	mc.Passwd = c.Password
	if c.Socket != "" {
		mc.Net, mc.Addr = "unix", c.Socket
	} else {
		mc.Net, mc.Addr = "tcp", fmt.Sprintf("%s:%d", c.Host, c.Port)
		mc.TLSConfig = "preferred"
	}
	mc.Timeout = 3 * time.Second
	mc.ReadTimeout = 5 * time.Second
	mc.WriteTimeout = 5 * time.Second
	mc.AllowNativePasswords = true
	return mc.FormatDSN()
}

// PSThread maps an OS thread to its performance_schema identity.
type PSThread struct {
	OSID   int
	Name   string // short name, e.g. "page_flush_coordinator_thread"
	ConnID int64  // processlist id, 0 for background threads
}

// Conn is one active processlist entry.
type Conn struct {
	ID      int64  `json:"id"`
	User    string `json:"user"`
	DB      string `json:"db"`
	Command string `json:"command"`
	Time    int64  `json:"time"`
	State   string `json:"state"`
	Info    string `json:"info"`
	OSID    int    `json:"os_tid,omitempty"` // OS thread id if performance_schema knows it
}

// Frame is what the UI shows: latest gauges, per-second rates and settings.
type Frame struct {
	Enabled   bool
	Connected bool
	Err       string
	Addr      string
	Version   string
	At        time.Time
	Interval  float64 // seconds between the two samples used for Rates

	Vars   map[string]string
	Gauges map[string]float64 // latest values of every numeric status var
	Rates  map[string]float64 // per-second deltas of counter status vars

	DirtyPct float64 // dirty / total buffer pool pages, %
	CkptAge  float64 // bytes
	CkptCap  float64 // bytes, redo capacity
	CkptPct  float64 // -1 when unknown

	Conns     []Conn
	OSThreads map[int]PSThread  // OS tid -> identity
	Paths     map[string]string // "data", "binlog", "redo", "tmp", "undo" -> dir
}

// Rate returns a per-second rate or 0.
func (f *Frame) Rate(name string) float64 {
	if f == nil || f.Rates == nil {
		return 0
	}
	return f.Rates[name]
}

// Var returns a server variable or "".
func (f *Frame) Var(name string) string {
	if f == nil || f.Vars == nil {
		return ""
	}
	return f.Vars[name]
}

// VarFloat returns a numeric server variable or 0.
func (f *Frame) VarFloat(name string) float64 {
	v, _ := strconv.ParseFloat(f.Var(name), 64)
	return v
}

// watchedVars are the settings that drive restore-time advice and path tags.
var watchedVars = []string{
	"version", "version_comment", "datadir", "tmpdir", "log_bin", "log_bin_basename",
	"innodb_log_group_home_dir", "innodb_data_home_dir", "innodb_undo_directory",
	"innodb_flush_log_at_trx_commit", "sync_binlog", "innodb_doublewrite",
	"innodb_io_capacity", "innodb_io_capacity_max", "innodb_flush_method",
	"innodb_buffer_pool_size", "innodb_redo_log_capacity", "innodb_log_file_size",
	"innodb_log_files_in_group", "innodb_log_buffer_size", "innodb_page_size",
	"innodb_flush_neighbors", "innodb_lru_scan_depth", "innodb_page_cleaners",
	"innodb_max_dirty_pages_pct", "innodb_max_dirty_pages_pct_lwm",
	"innodb_read_io_threads", "innodb_write_io_threads", "innodb_adaptive_flushing",
	"binlog_format", "innodb_dedicated_server",
}

// counterVars are status vars reported as rates. Everything numeric is
// also kept in Gauges.
var counterVars = map[string]bool{}

func init() {
	for _, n := range []string{
		"Innodb_data_reads", "Innodb_data_writes", "Innodb_data_read", "Innodb_data_written",
		"Innodb_data_fsyncs", "Innodb_os_log_written", "Innodb_os_log_fsyncs", "Innodb_log_waits",
		"Innodb_log_write_requests", "Innodb_buffer_pool_pages_flushed", "Innodb_buffer_pool_wait_free",
		"Innodb_buffer_pool_reads", "Innodb_buffer_pool_read_requests", "Innodb_dblwr_pages_written",
		"Innodb_dblwr_writes", "Innodb_pages_written", "Innodb_pages_read",
		"Innodb_rows_inserted", "Innodb_rows_updated", "Innodb_rows_deleted", "Innodb_rows_read",
		"Questions", "Com_commit", "Com_insert", "Com_load", "Innodb_redo_log_current_lsn",
		"Innodb_lsn_current", "Binlog_bytes_written",
	} {
		counterVars[n] = true
	}
}

type sample struct {
	at     time.Time
	status map[string]float64
}

// Monitor polls one server in the background.
type Monitor struct {
	cfg Config

	mu     sync.Mutex
	latest Frame

	db        *sql.DB
	prev      *sample
	vars      map[string]string
	varsAt    time.Time
	threads   map[int]PSThread
	threadsAt time.Time
	lsnAt     time.Time
	lsnAge    float64
	backoff   time.Duration
	nextTry   time.Time
}

// New returns a monitor; call Run to start it.
func New(cfg Config) *Monitor {
	return &Monitor{cfg: cfg, latest: Frame{Enabled: true, Addr: cfg.Addr(), CkptPct: -1}}
}

// Latest returns the most recent frame. Safe for concurrent use.
func (m *Monitor) Latest() *Frame {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.latest
	return &f
}

// Run polls until ctx is done. interval is read every cycle so the UI can
// change it.
func (m *Monitor) Run(ctx context.Context, interval func() time.Duration) {
	for {
		m.Poll(ctx)
		select {
		case <-ctx.Done():
			if m.db != nil {
				m.db.Close()
			}
			return
		case <-time.After(interval()):
		}
	}
}

// Poll takes one sample and updates Latest.
func (m *Monitor) Poll(ctx context.Context) {
	now := time.Now()
	if now.Before(m.nextTry) {
		return
	}
	if err := m.poll(ctx, now); err != nil {
		if m.db != nil {
			m.db.Close()
			m.db = nil
		}
		m.prev = nil
		if m.backoff == 0 {
			m.backoff = time.Second
		} else if m.backoff < 30*time.Second {
			m.backoff *= 2
		}
		m.nextTry = now.Add(m.backoff)
		m.mu.Lock()
		m.latest.Connected = false
		m.latest.Err = err.Error()
		m.mu.Unlock()
		return
	}
	m.backoff = 0
}

func (m *Monitor) poll(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if m.db == nil {
		db, err := sql.Open("mysql", m.cfg.dsn())
		if err != nil {
			return err
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		db.SetConnMaxLifetime(0)
		if err := db.PingContext(ctx); err != nil {
			db.Close()
			return err
		}
		m.db = db
		m.varsAt = time.Time{}
		m.threadsAt = time.Time{}
	}

	status, err := m.readStatus(ctx)
	if err != nil {
		return err
	}
	cur := &sample{at: now, status: status}

	if m.vars == nil || now.Sub(m.varsAt) > 60*time.Second {
		if v, err := m.readVars(ctx); err == nil {
			m.vars, m.varsAt = v, now
		} else if m.vars == nil {
			return err
		}
	}
	conns, connErr := m.readProcesslist(ctx)
	// Re-read the OS thread map every 10 s, or sooner when a connection we
	// cannot map shows up (restore tools open new connections often).
	refresh := now.Sub(m.threadsAt) > 10*time.Second
	if !refresh && m.threads != nil && now.Sub(m.threadsAt) > time.Second {
		known := make(map[int64]bool, len(m.threads))
		for _, t := range m.threads {
			known[t.ConnID] = true
		}
		for _, c := range conns {
			if !known[c.ID] {
				refresh = true
				break
			}
		}
	}
	if refresh {
		// performance_schema may be off or not grantable; that only loses names.
		if t, err := m.readThreads(ctx); err == nil {
			m.threads = t
		} else {
			m.threads = nil
		}
		m.threadsAt = now
	}

	f := Frame{
		Enabled: true, Connected: true, Addr: m.cfg.Addr(), At: now,
		Vars: m.vars, Gauges: status, Rates: map[string]float64{},
		OSThreads: m.threads, CkptPct: -1,
	}
	if connErr != nil {
		f.Err = "processlist: " + connErr.Error()
	}
	f.Version = strings.TrimSpace(m.vars["version"] + " " + m.vars["version_comment"])

	// Rates, with a restart (Uptime going backwards) resetting the baseline.
	if p := m.prev; p != nil && status["Uptime"] >= p.status["Uptime"] {
		dt := now.Sub(p.at).Seconds()
		if dt > 0 {
			f.Interval = dt
			for k := range counterVars {
				c, ok1 := status[k]
				o, ok2 := p.status[k]
				if ok1 && ok2 && c >= o {
					f.Rates[k] = (c - o) / dt
				}
			}
		}
	}
	m.prev = cur

	if tot := status["Innodb_buffer_pool_pages_total"]; tot > 0 {
		f.DirtyPct = 100 * status["Innodb_buffer_pool_pages_dirty"] / tot
	}
	m.checkpoint(ctx, now, &f)
	f.Paths = mysqlPaths(m.vars)

	for i := range conns {
		for tid, t := range m.threads {
			if t.ConnID == conns[i].ID {
				conns[i].OSID = tid
				break
			}
		}
	}
	f.Conns = conns

	m.mu.Lock()
	m.latest = f
	m.mu.Unlock()
	return nil
}

func (m *Monitor) readStatus(ctx context.Context) (map[string]float64, error) {
	rows, err := m.db.QueryContext(ctx, "SHOW GLOBAL STATUS")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]float64, 512)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			out[k] = n
		}
	}
	return out, rows.Err()
}

func (m *Monitor) readVars(ctx context.Context) (map[string]string, error) {
	q := "SHOW GLOBAL VARIABLES WHERE Variable_name IN ('" + strings.Join(watchedVars, "','") + "')"
	rows, err := m.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (m *Monitor) readThreads(ctx context.Context) (map[int]PSThread, error) {
	rows, err := m.db.QueryContext(ctx,
		"SELECT THREAD_OS_ID, NAME, IFNULL(PROCESSLIST_ID,0) FROM performance_schema.threads WHERE THREAD_OS_ID IS NOT NULL")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]PSThread{}
	for rows.Next() {
		var t PSThread
		if err := rows.Scan(&t.OSID, &t.Name, &t.ConnID); err != nil {
			return nil, err
		}
		if i := strings.LastIndexByte(t.Name, '/'); i >= 0 {
			t.Name = t.Name[i+1:]
		}
		out[t.OSID] = t
	}
	return out, rows.Err()
}

func (m *Monitor) readProcesslist(ctx context.Context) ([]Conn, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT ID, IFNULL(USER,''), IFNULL(DB,''), IFNULL(COMMAND,''),
		IFNULL(TIME,0), IFNULL(STATE,''), IFNULL(LEFT(INFO,300),'')
		FROM information_schema.PROCESSLIST
		WHERE COMMAND NOT IN ('Sleep','Daemon','Binlog Dump','Binlog Dump GTID') AND ID <> CONNECTION_ID()
		ORDER BY TIME DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conn
	for rows.Next() {
		var c Conn
		if err := rows.Scan(&c.ID, &c.User, &c.DB, &c.Command, &c.Time, &c.State, &c.Info); err != nil {
			return nil, err
		}
		c.Info = strings.Join(strings.Fields(c.Info), " ")
		out = append(out, c)
	}
	return out, rows.Err()
}

var (
	reLSN  = regexp.MustCompile(`(?m)^Log sequence number\s+(\d+)`)
	reCkpt = regexp.MustCompile(`(?m)^Last checkpoint at\s+(\d+)`)
)

// checkpoint fills checkpoint age and redo capacity using, in order:
// MySQL 8.0.30+ status vars, MariaDB status vars, SHOW ENGINE INNODB STATUS.
func (m *Monitor) checkpoint(ctx context.Context, now time.Time, f *Frame) {
	g := f.Gauges
	capacity := f.VarFloat("innodb_redo_log_capacity")
	if v := g["Innodb_redo_log_capacity_resized"]; v > 0 {
		capacity = v
	}
	if capacity == 0 {
		files := f.VarFloat("innodb_log_files_in_group")
		if files == 0 {
			files = 1
		}
		capacity = f.VarFloat("innodb_log_file_size") * files
	}
	cur, ok1 := g["Innodb_redo_log_current_lsn"]
	ck, ok2 := g["Innodb_redo_log_checkpoint_lsn"]
	switch {
	case ok1 && ok2:
		f.CkptAge = cur - ck
	case g["Innodb_checkpoint_age"] > 0 || g["Innodb_checkpoint_max_age"] > 0:
		f.CkptAge = g["Innodb_checkpoint_age"]
	default:
		// SHOW ENGINE INNODB STATUS is heavy; refresh at most every 5 s.
		if now.Sub(m.lsnAt) >= 5*time.Second {
			m.lsnAt = now
			var typ, name, text string
			if err := m.db.QueryRowContext(ctx, "SHOW ENGINE INNODB STATUS").Scan(&typ, &name, &text); err == nil {
				m.lsnAge = ParseCheckpointAge(text)
			} else {
				m.lsnAge = -1
			}
		}
		if m.lsnAge < 0 {
			return
		}
		f.CkptAge = m.lsnAge
	}
	f.CkptCap = capacity
	if capacity > 0 {
		f.CkptPct = 100 * f.CkptAge / capacity
	}
}

// ParseCheckpointAge returns LSN - last checkpoint from InnoDB status text,
// or -1 when the lines are missing.
func ParseCheckpointAge(text string) float64 {
	a := reLSN.FindStringSubmatch(text)
	b := reCkpt.FindStringSubmatch(text)
	if a == nil || b == nil {
		return -1
	}
	l, _ := strconv.ParseFloat(a[1], 64)
	c, _ := strconv.ParseFloat(b[1], 64)
	return l - c
}

// mysqlPaths returns the directories that hold each kind of file, so the
// device view can tag the volumes they live on.
func mysqlPaths(v map[string]string) map[string]string {
	if v == nil {
		return nil
	}
	data := strings.TrimRight(v["datadir"], "/")
	abs := func(p string) string {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == "./" {
			return data
		}
		if !strings.HasPrefix(p, "/") {
			return path.Join(data, p)
		}
		return strings.TrimRight(p, "/")
	}
	out := map[string]string{}
	if data != "" {
		out["data"] = data
	}
	if strings.EqualFold(v["log_bin"], "ON") && v["log_bin_basename"] != "" {
		out["binlog"] = path.Dir(abs(v["log_bin_basename"]))
	}
	out["redo"] = abs(v["innodb_log_group_home_dir"])
	if t := v["tmpdir"]; t != "" {
		out["tmp"] = strings.Split(t, ":")[0]
	}
	if u := v["innodb_undo_directory"]; u != "" {
		out["undo"] = abs(u)
	}
	for k, p := range out {
		if p == "" {
			delete(out, k)
		}
	}
	return out
}
