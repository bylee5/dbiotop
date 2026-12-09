# dbiotop

MySQL 서버에서 데이터 복구(또는 대량 적재) 중 I/O 병목을 찾기 위한 터미널 모니터입니다.
한 화면에서 다음을 봅니다.

- 장치별 IOPS, MB/s, await, 큐 길이 (`iostat -x`와 같은 계산)
- **설정한 한도 대비 사용률** (EBS 볼륨별, 인스턴스 전체)
- CPU (iowait, steal), I/O pressure(PSI), dirty/writeback 메모리
- I/O를 많이 하는 프로세스, mysqld 스레드(InnoDB 스레드 이름 포함)
- InnoDB 상태: redo 생성량, 체크포인트 나이, dirty 페이지, free page 대기, 연결별 I/O
- 위 값을 바탕으로 한 진단 문구 (한도 도달, redo 부족, 복구용 설정 제안 등)

Amazon Linux 2023 (x86_64)용 정적 바이너리이며, 실행 환경에 별도 패키지가 필요 없습니다.

## 데모

아래는 `--snapshot`으로 찍은 실제 출력입니다. TUI에서는 경고가 노란색, 위험이 빨간색으로 강조됩니다.

캡처 환경은 다음과 같습니다.
- MySQL 8.4 컨테이너에 연결 4개가 `INSERT ... SELECT`를 반복하는 상황 (buffer pool 128MB, redo 100MB)
- AL2023 컨테이너에서 dbiotop 실행
- 장치(`sdc`)는 Docker VM의 디스크입니다. `--limit sdc=iops:3000,mbps:125`는 gp3 기본값을 흉내 내려고 지정한 값입니다.

**개요 (`O`)**: 장치와 한도 대비 사용률, I/O 상위 프로세스, 진단 문구

```
dbiotop  db01  02:20:28  Δ1.0s  [O] overview   ?:help q:quit
CPU usr   0.0  sys   0.3  iowait  11.8  steal  0.0  idle  87.9  (16 cpu)  run 1 blocked 1
MEM total 5.8G  avail 3.8G  cached 536.0M  dirty 14.6M  writeback 0   INSTANCE 539 IOPS 17.5MB/s IOPS 3% MB/s 3%
SQL 8.4.13  redo 3.0M/s  data W 4.5M/s R 16.5M/s  dirty 7%  ckpt 18%  ins 9574/s  thr 3/2
 ! sdc 쓰기 지연 122.3ms, 큐 35.8 — 장치가 요청을 못 따라가는 중
 ! sdc 읽기 지연 30.0ms, 큐 35.8
 ! innodb_io_capacity_max(20000)가 data 볼륨 IOPS 한도(3000)보다 큼 — flush가 장치 한도에 부딪힘

DEVICE         MOUNT            ROLE            r/s     w/s   rMB/s   wMB/s r_await w_await    aqu %util IOPS% MB/s%
sdc            /var/lib/mysql   data,redo,~     348     191     5.4    12.1   30.00  122.32   35.8    99   18%   14%
[instance]                                      348     191     5.4    12.1    0.00    0.00    0.0     0    3%    3%

    PID USER     S   CPU% IODLY%  READ/s WRITE/s COMMAND
      1 mysql    S    7.0      -    5.1M   13.4M mysqld --innodb-redo-log-capacity=104857600
```

**MySQL (`M`)**: InnoDB 지표, 설정, 경로→장치, 진단, 활성 연결별 I/O.
buffer pool이 dirty 페이지로 가득 차서(94.6%) free page 대기가 생기고 있습니다.

```
dbiotop  db01  02:21:01  Δ1.0s  [M] mysql   ?:help q:quit
CPU usr   0.2  sys   0.1  iowait  21.7  steal  0.0  idle  78.0  (16 cpu)  run 2 blocked 3
MEM total 5.8G  avail 3.8G  cached 536.9M  dirty 444.0K  writeback 0   INSTANCE 196 IOPS 2.9MB/s IOPS 1% MB/s 0%
SQL 8.4.13  redo 55.4K/s  data W 1.9M/s R 216.5K/s  dirty 95%  ckpt 0%  ins 1002/s  thr 6/5

InnoDB  redo 55.4K/s (fsync 9/s)  data W 1.9M/s (135/s) R 216.5K/s (14/s)  fsync 9/s  flushed 0 pg/s  dblwr 0/s
BufPool dirty 94.6% (7746 / 8192 pages)  wait_free 116/s  log_waits 0/s  disk reads 14/s  ckpt age 121.5K / 100.0M (0%)
Rows    ins 1002/s  upd 0/s  del 0/s  read 1005/s   QPS 3  commit 0/s  threads 6 running / 5 connected
Config  trx_commit=1 sync_binlog=1 log_bin=ON doublewrite=ON io_capacity=10000/20000 flush=O_DIRECT redo=100.0M bp=128.0M
Paths   data=/var/lib/mysql→sdc  redo=/var/lib/mysql→sdc  binlog=/var/lib/mysql→sdc  undo=/var/lib/mysql→sdc  tmp=/tmp→?

 ! sdc 쓰기 지연 33.7ms, 큐 7.5 — 장치가 요청을 못 따라가는 중
 ! free page 대기 116/s — page cleaner가 dirty 페이지를 못 비움 (innodb_io_capacity_max, innodb_lru_scan_depth, 장치 한도 확인)
 ! innodb_io_capacity_max(20000)가 data 볼륨 IOPS 한도(3000)보다 큼 — flush가 장치 한도에 부딪힘
 i innodb_flush_log_at_trx_commit=1 — 커밋마다 redo fsync. 복구 중엔 2로 낮추면 fsync 감소 (OS 장애 시 최대 ~1초 유실)
 i binlog 기록 중 + sync_binlog=1 — 복제가 필요 없으면 복구 세션에서 SET sql_log_bin=0, 아니면 sync_binlog 완화 고려
 i doublewrite 활성 — 데이터 페이지가 두 번 기록됨 (dblwr 0B/s)

      ID USER       DB         CMD       TIME STATE               READ/s WRITE/s  CPU% INFO
      34 root       t          Query       18 executing           191.9K  275.9K     0 insert into a(p,q) select p,q from a limit~
      35 root       t          Query       17 executing                0  367.8K     0 insert into a(p,q) select p,q from a limit~
      36 root       t          Query       17 executing                0  367.8K     1 insert into a(p,q) select p,q from a limit~
      37 root       t          Query       16 executing           495.8K  303.9K     1 insert into a(p,q) select p,q from a limit~
```

**mysqld 스레드 (`T`)**: `performance_schema` 이름과 연결 ID가 붙은 OS 스레드별 I/O.
연결 스레드들이 `D` 상태(I/O 대기)로 묶여 있습니다.

```
dbiotop  db01  02:21:03  Δ1.0s  [T] mysqld threads   ?:help q:quit
CPU usr   0.2  sys   0.2  iowait  22.6  steal  0.0  idle  76.9  (16 cpu)  run 3 blocked 3
MEM total 5.8G  avail 3.8G  cached 537.0M  dirty 700.0K  writeback 0   INSTANCE 277 IOPS 4.2MB/s IOPS 1% MB/s 1%
SQL 8.4.13  redo 84.2K/s  data W 2.5M/s R 734.8K/s  dirty 93%  ckpt 0%  ins 1069/s  thr 6/5
 ! sdc 쓰기 지연 19.9ms, 큐 6.7 — 장치가 요청을 못 따라가는 중
 ! free page 대기 150/s — page cleaner가 dirty 페이지를 못 비움 (innodb_io_capacity_max, innodb_lru_scan_depth, 장치 한도 확인)
 ! innodb_io_capacity_max(20000)가 data 볼륨 IOPS 한도(3000)보다 큼 — flush가 장치 한도에 부딪힘

    TID NAME                               OS_NAME         S   CPU% IODLY%  READ/s WRITE/s     CONN
    209 page_flush_coordinator_thread      ib_pg_flush_co  D    1.0      -       0    1.4M
    402 one_connection                     connection      D    0.0      -       0  671.6K       37
    247 one_connection                     connection      D    0.0      -       0  639.6K       36
    312 one_connection                     connection      D    1.0      -       0  639.6K       35
    271 one_connection                     connection      D    0.0      -  367.8K  339.8K       34
    214 log_writer_thread                  ib_log_writer   S    1.0      -       0  171.9K
```

`IODLY%`가 `-`인 것은 캡처 환경에서 `kernel.task_delayacct`가 꺼져 있었기 때문입니다.

## 설치

[Releases](https://github.com/bylee5/dbiotop/releases)의 RPM으로 설치합니다 (Amazon Linux 2023, x86_64).

```sh
sudo dnf install -y https://github.com/bylee5/dbiotop/releases/download/v0.1.0/dbiotop-0.1.0-1.amzn2023.x86_64.rpm
```

RPM을 쓰지 않는 환경이라면 tar.gz를 받아 바이너리만 복사해도 됩니다. 정적 바이너리라 의존성이 없습니다.

```sh
curl -LO https://github.com/bylee5/dbiotop/releases/download/v0.1.0/dbiotop-0.1.0-linux-amd64.tar.gz
tar xzf dbiotop-0.1.0-linux-amd64.tar.gz
sudo install -m 0755 dbiotop-0.1.0-linux-amd64/dbiotop /usr/local/bin/dbiotop
```

## 빌드

```sh
make build                 # 바이너리: bin/dbiotop (linux/amd64, CGO 없음)
.\build.ps1 -Test          # Windows에서 같은 결과
packaging/rpm/build.sh     # RPM + tar.gz + SHA256SUMS → dist/ (docker 필요)
```

다른 사용자 프로세스(mysqld 등)의 `/proc/<pid>/io`를 읽으려면 root 권한이 필요합니다. `sudo`로 실행하세요.
sudo 없이 쓰려면 다음과 같이 권한을 부여합니다.

```sh
sudo setcap cap_sys_ptrace,cap_dac_read_search+ep /usr/local/bin/dbiotop
```

선택 사항: 프로세스별 I/O 대기 비율(`IODLY%`)을 보려면 지연 회계를 켭니다(재부팅 시 초기화).

```sh
sudo sysctl -w kernel.task_delayacct=1
```

## 사용 예

```sh
# 한도 지정 후 실행 (볼륨은 커널 이름, dm 이름, EBS volume-id 중 무엇으로든 지정)
sudo dbiotop --limit vol-0123456789abcdef0=iops:16000,mbps:1000 \
             --limit nvme2n1=iops:3000,mbps:125 \
             --instance-limit iops:40000,mbps:1250

# MySQL 화면으로 시작
sudo dbiotop -S /var/lib/mysql/mysql.sock -u dbiotop --ask-pass -m M

# 복구 내내 기록 (JSON Lines). 나중에 jq 등으로 분석
sudo dbiotop -b -i 5 --json > restore-io.jsonl

# 지금 화면을 텍스트로 한 번 출력 (슬랙 등에 붙여 넣기용)
sudo dbiotop --snapshot -m M --width 160
```

### 한도 값 찾기

| 한도 | 확인 방법 |
|---|---|
| 볼륨 (gp3/io2) | `aws ec2 describe-volumes --volume-ids vol-... --query 'Volumes[].[VolumeId,VolumeType,Iops,Throughput]'` |
| 인스턴스 | `aws ec2 describe-instance-types --instance-types r6i.2xlarge --query 'InstanceTypes[].EbsInfo.EbsOptimizedInfo'` |

- 볼륨 ID는 `D` 화면의 `VOLUME` 열에 표시됩니다. NVMe serial에서 읽은 값입니다.
- 인스턴스 한도는 Baseline(지속)과 Maximum(버스트, 하루 30분)이 있습니다. 복구처럼 오래 걸리는 작업에는 **Baseline**을 넣으세요.
- `mbps`는 MiB/s입니다. AWS가 EBS 처리량을 표기하는 단위와 같습니다.

## 화면

| 키 | 화면 |
|---|---|
| `O` | 개요: 장치 + I/O 상위 프로세스 |
| `D` | 장치 상세: 요청 크기, in-flight, 한도, 볼륨 ID (`a`: 파티션 표시) |
| `P` | 프로세스 상세: rchar/wchar(페이지 캐시 포함) |
| `T` | mysqld 스레드: `performance_schema` 이름, 연결 ID |
| `M` | MySQL: InnoDB 지표, 설정, 경로→장치, 진단, 활성 연결별 I/O |
| `C` | CPU 코어별 |

기타 키:

| 키 | 동작 |
|---|---|
| `<` `>` | 정렬 열 변경 |
| `r` | 정렬 역순 |
| `/` | 필터 |
| `c` | 필터 해제 |
| `i` | I/O 없는 행 표시 |
| `s` | 갱신 주기 변경 |
| `p` | 일시정지 |
| `space` | 즉시 갱신 |
| `?` | 도움말 |
| `q` | 종료 |

### 해석할 때 주의할 점

- **NVMe/EBS에서는 `%util`이 맞지 않습니다.** 요청을 병렬로 처리하므로 100%여도 여유가 있을 수 있습니다. 포화 여부는 `IOPS%`, `MB/s%`, `w_await`, `aqu`로 판단하세요.
- **EBS 한도에 닿으면 IOPS%/MB/s%가 100% 근처에서 평평해지고 await가 오릅니다.** 볼륨 한도는 여유가 있는데 인스턴스 한도(`[instance]` 행)가 꽉 찼다면, 볼륨을 올려도 소용없습니다.
- **프로세스별 `WRITE/s`는 버퍼 쓰기가 일어난 시점에 집계됩니다.** 디스크에 실제로 쓰는 일은 나중에 커널 스레드가 합니다. InnoDB 데이터 파일처럼 `O_DIRECT`로 쓰는 경우는 실제 쓰기와 같습니다.
- **`ROLE` 열**은 MySQL의 datadir, redo, binlog, undo, tmpdir이 어느 장치에 있는지 보여 줍니다. mysqld의 마운트 네임스페이스를 기준으로 계산합니다.

## MySQL 연결

연결 정보는 아래 순서로 읽고, 뒤에 오는 것이 앞의 값을 덮어씁니다.

1. `~/.my.cnf`(또는 `--defaults-file`)의 `[client]`/`[mysql]`
2. `~/.dbiotop.conf`의 `[mysql]`
3. `MYSQL_PWD`
4. `-h -P -u -p -S` 옵션

호스트를 지정하지 않으면 일반적인 소켓 경로를 찾아 씁니다. MySQL이 필요 없으면 `--no-mysql`을 주세요.

모니터링 계정에 필요한 권한은 다음과 같습니다.

```sql
CREATE USER 'dbiotop'@'localhost' IDENTIFIED BY '...';
GRANT PROCESS ON *.* TO 'dbiotop'@'localhost';                 -- processlist, SHOW ENGINE INNODB STATUS
GRANT SELECT ON performance_schema.* TO 'dbiotop'@'localhost'; -- 스레드 이름, 연결↔OS 스레드 매핑
```

- 연결이 끊겨도 OS 지표는 계속 보입니다. 재접속은 1초에서 시작해 최대 30초 간격으로 시도합니다.
- 체크포인트 나이는 버전에 따라 다른 방법으로 구합니다.
  - MySQL 8.0.30 이상: `Innodb_redo_log_*_lsn`
  - MariaDB: `Innodb_checkpoint_age`
  - 그 외: `SHOW ENGINE INNODB STATUS`(5초 주기)

## 설정 파일

[dbiotop.conf.example](dbiotop.conf.example)을 `~/.dbiotop.conf`로 복사합니다. sudo로 실행할 때는 `/root/.dbiotop.conf`입니다.
한도, 갱신 주기, 시작 화면, MySQL 연결을 넣을 수 있습니다.

## 데이터 출처

| 항목 | 파일 |
|---|---|
| 장치 | `/proc/diskstats`, `/sys/block/*` (EBS serial, dm 이름, slaves) |
| CPU, 메모리 | `/proc/stat`, `/proc/meminfo`, `/proc/pressure/io` |
| 프로세스·스레드 | `/proc/<pid>/{stat,io,status,cmdline}`, `/proc/<pid>/task/<tid>/{stat,io}` |
| 마운트 | `/proc/self/mountinfo`, `/proc/<mysqld pid>/mountinfo` |
| MySQL | `SHOW GLOBAL STATUS`, `SHOW GLOBAL VARIABLES`(60초 캐시), `performance_schema.threads`, `information_schema.PROCESSLIST` |

## 개발

```sh
make test    # 단위 테스트 (가짜 /proc·/sys 트리 기반, Windows에서도 실행됨)
make vet
```

구조:

```
cmd/dbiotop/        CLI, 배치(TSV/JSON), --snapshot
internal/procfs/    /proc, /sys 파서
internal/sampler/   스냅샷 수집 (프로세스 캐시, mysqld 스레드 펼치기)
internal/model/     두 스냅샷 → 초당 값, 한도 대비 %, MySQL 경로 태깅
internal/mysqlmon/  MySQL 수집 (상태, 변수, 체크포인트, 스레드 매핑, processlist)
internal/advice/    진단 규칙
internal/view/      화면 구성 (TUI와 배치가 함께 사용)
internal/ui/        tcell TUI
```
