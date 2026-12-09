// Package advice turns a frame into short, ranked findings about what is
// limiting I/O during a MySQL restore.
package advice

import (
	"fmt"
	"sort"
	"strings"

	"github.com/bylee5/dbiotop/internal/model"
)

// Level orders findings.
type Level int

const (
	Info Level = iota
	Warn
	Crit
)

func (l Level) String() string {
	return [...]string{"INFO", "WARN", "CRIT"}[l]
}

// Hint is one finding.
type Hint struct {
	Level Level
	Text  string
}

// Thresholds for limit utilisation, in percent.
const (
	WarnPct = 80.0
	CritPct = 95.0
)

// Evaluate returns findings, most severe first.
func Evaluate(f *model.Frame) []Hint {
	if f == nil || f.Interval <= 0 {
		return nil
	}
	var h []Hint
	add := func(l Level, format string, a ...any) { h = append(h, Hint{l, fmt.Sprintf(format, a...)}) }

	// Device and instance limits.
	unset := 0
	for _, d := range f.Devices {
		if d.Kind != "disk" && d.Kind != "dm" && d.Kind != "md" {
			continue
		}
		name := devName(d)
		if pct := d.MaxPct(); pct >= WarnPct {
			lvl := Warn
			if pct >= CritPct {
				lvl = Crit
			}
			what := "IOPS"
			if d.MBPct > d.IOPSPct {
				what = "처리량"
			}
			add(lvl, "%s %s 한도 %.0f%% 사용 — 볼륨 %s 상향(gp3/io2 수정) 또는 쓰기량 감소 필요", name, what, pct, what)
		} else if d.EBS && d.Kind == "disk" && d.Limit.IsZero() && d.IOPS() > 0 {
			unset++
		}
		if d.Kind == "disk" && d.WIOPS > 50 && d.WAwait > 10 {
			add(Warn, "%s 쓰기 지연 %.1fms, 큐 %.1f — 장치가 요청을 못 따라가는 중", name, d.WAwait, d.AquSz)
		}
		if d.Kind == "disk" && d.RIOPS > 50 && d.RAwait > 10 {
			add(Warn, "%s 읽기 지연 %.1fms, 큐 %.1f", name, d.RAwait, d.AquSz)
		}
	}
	if f.HasInst {
		if pct := f.Instance.MaxPct(); pct >= WarnPct {
			lvl := Warn
			if pct >= CritPct {
				lvl = Crit
			}
			add(lvl, "인스턴스 EBS 한도 %.0f%% 사용 — 볼륨을 올려도 효과 없음, 인스턴스 타입 상향 필요", pct)
		}
	}
	if unset > 0 {
		add(Info, "EBS 볼륨 %d개에 한도 미설정 — --limit DEV=iops:N,mbps:N 로 지정하면 사용률 계산", unset)
	}

	// CPU and kernel signals.
	if f.CPU.Steal >= 10 {
		add(Warn, "CPU steal %.0f%% — 하이퍼바이저가 CPU를 회수 중 (버스터블 크레딧 소진 확인)", f.CPU.Steal)
	}
	if f.CPU.IOWait >= 30 {
		add(Info, "CPU iowait %.0f%% — CPU가 I/O 완료를 기다리는 시간이 큼", f.CPU.IOWait)
	}
	if f.PSIAvail && f.PSIFull >= 20 {
		add(Warn, "I/O pressure full %.0f%% — 모든 작업이 I/O로 멈춘 시간 비율", f.PSIFull)
	}
	if f.Mem.MemTotal > 0 && f.Mem.Dirty > f.Mem.MemTotal/10 {
		add(Info, "dirty page cache %s (메모리의 %.0f%%) — 버퍼 쓰기가 밀려 있음 (binlog·임시파일 등)",
			human(float64(f.Mem.Dirty)), 100*float64(f.Mem.Dirty)/float64(f.Mem.MemTotal))
	}
	if f.IODenied > 0 {
		add(Warn, "프로세스 %d개의 I/O 정보를 읽을 권한 없음 — root(sudo)로 실행 필요", f.IODenied)
	}

	h = append(h, mysqlHints(f)...)

	sort.SliceStable(h, func(i, j int) bool { return h[i].Level > h[j].Level })
	return h
}

func mysqlHints(f *model.Frame) []Hint {
	m := f.MySQL
	if m == nil || !m.Connected || m.Interval <= 0 {
		return nil
	}
	var h []Hint
	add := func(l Level, format string, a ...any) { h = append(h, Hint{l, fmt.Sprintf(format, a...)}) }

	writing := m.Rate("Innodb_os_log_written") > 1<<20 ||
		m.Rate("Innodb_rows_inserted")+m.Rate("Innodb_rows_updated")+m.Rate("Innodb_rows_deleted") > 100

	if m.CkptPct >= 90 {
		add(Crit, "체크포인트 나이 %.0f%% — redo 공간 부족으로 sync flush·쓰기 정지 위험. innodb_redo_log_capacity 증가 (8.0.30+ 온라인 변경)", m.CkptPct)
	} else if m.CkptPct >= 75 {
		add(Warn, "체크포인트 나이 %.0f%% — 강제(적응형) flush 구간. redo 용량 증가 또는 flush 처리량 확인", m.CkptPct)
	}
	if r := m.Rate("Innodb_buffer_pool_wait_free"); r > 0 {
		add(Warn, "free page 대기 %.0f/s — page cleaner가 dirty 페이지를 못 비움 (innodb_io_capacity_max, innodb_lru_scan_depth, 장치 한도 확인)", r)
	}
	if r := m.Rate("Innodb_log_waits"); r > 0 {
		add(Warn, "redo log buffer 대기 %.0f/s — innodb_log_buffer_size 증가 고려", r)
	}

	if writing {
		if m.Var("innodb_flush_log_at_trx_commit") == "1" {
			add(Info, "innodb_flush_log_at_trx_commit=1 — 커밋마다 redo fsync. 복구 중엔 2로 낮추면 fsync 감소 (OS 장애 시 최대 ~1초 유실)")
		}
		if strings.EqualFold(m.Var("log_bin"), "ON") && m.Var("sync_binlog") == "1" {
			add(Info, "binlog 기록 중 + sync_binlog=1 — 복제가 필요 없으면 복구 세션에서 SET sql_log_bin=0, 아니면 sync_binlog 완화 고려")
		}
		if strings.EqualFold(m.Var("innodb_doublewrite"), "ON") {
			add(Info, "doublewrite 활성 — 데이터 페이지가 두 번 기록됨 (dblwr %s/s)", human(m.Rate("Innodb_dblwr_pages_written")*pageSize(m.VarFloat("innodb_page_size"))))
		}
	}

	// innodb_io_capacity against the volume that holds the data directory.
	if d, ok := f.DeviceByTag("data"); ok && d.Limit.IOPS > 0 {
		capMax := m.VarFloat("innodb_io_capacity_max")
		capBase := m.VarFloat("innodb_io_capacity")
		if capMax > d.Limit.IOPS {
			add(Warn, "innodb_io_capacity_max(%.0f)가 data 볼륨 IOPS 한도(%.0f)보다 큼 — flush가 장치 한도에 부딪힘", capMax, d.Limit.IOPS)
		}
		lwm := m.VarFloat("innodb_max_dirty_pages_pct")
		if lwm == 0 {
			lwm = 90
		}
		if m.DirtyPct >= lwm*0.8 && capBase > 0 && capBase < d.Limit.IOPS/4 && d.IOPSPct < 70 {
			add(Info, "dirty 페이지 %.0f%%인데 innodb_io_capacity(%.0f)가 data 볼륨 한도(%.0f IOPS) 대비 낮음 — 상향 고려", m.DirtyPct, capBase, d.Limit.IOPS)
		}
	}
	return h
}

func devName(d model.Device) string {
	n := d.Label
	if d.VolumeID != "" {
		n += "(" + d.VolumeID + ")"
	}
	return n
}

func pageSize(v float64) float64 {
	if v <= 0 {
		return 16384
	}
	return v
}

func human(b float64) string {
	units := []string{"B", "K", "M", "G", "T"}
	i := 0
	for b >= 1024 && i < len(units)-1 {
		b /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f%s", b, units[i])
	}
	return fmt.Sprintf("%.1f%s", b, units[i])
}
