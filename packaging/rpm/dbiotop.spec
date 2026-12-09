# dbiotop RPM (Amazon Linux 2023, EL9 계열)
#
# 직접 rpmbuild 하지 말고 packaging/rpm/build.sh 를 쓰세요.
# build.sh 가 정적 Go 바이너리를 만들어 _srcdir/bin/dbiotop 에 두고
# 이 spec 은 그것을 그대로 담는다.
#
# 필요한 정의: pkg_version, _srcdir

%global debug_package %{nil}
# 이미 strip 된 정적 바이너리: 후처리(strip, build-id) 생략
%global __os_install_post %{nil}
%global _build_id_links none

Name:           dbiotop
Version:        %{pkg_version}
Release:        1%{?dist}
Summary:        I/O bottleneck monitor for MySQL hosts (devices vs EBS limits, processes, InnoDB)
License:        MIT
URL:            https://github.com/bylee5/dbiotop
ExclusiveArch:  x86_64

%description
dbiotop is a terminal monitor for diagnosing I/O bottlenecks on MySQL /
MariaDB hosts, e.g. during data restores. It shows per-device IOPS, MB/s,
await and queue depth (iostat -x), utilisation against configured EBS
volume and instance limits, CPU iowait/steal and I/O pressure, the
processes and mysqld threads doing I/O, and InnoDB state: redo rate,
checkpoint age, dirty pages, free-page waits and per-connection I/O,
with ranked findings. Static binary, no runtime dependencies.

%prep
# 소스와 바이너리는 _srcdir 에서 바로 가져온다.

%build
# build.sh 에서 이미 빌드했다.

%install
install -D -m 0755 %{_srcdir}/bin/dbiotop %{buildroot}%{_bindir}/dbiotop
install -d %{buildroot}%{_docdir}/%{name} %{buildroot}%{_licensedir}/%{name}
install -m 0644 %{_srcdir}/README.md %{_srcdir}/dbiotop.conf.example %{buildroot}%{_docdir}/%{name}/
install -m 0644 %{_srcdir}/LICENSE %{buildroot}%{_licensedir}/%{name}/

%files
%license %{_licensedir}/%{name}/LICENSE
%doc %{_docdir}/%{name}/README.md
%doc %{_docdir}/%{name}/dbiotop.conf.example
%{_bindir}/dbiotop

%changelog
* Wed Dec 09 2026 bylee5 - 0.1.0-1
- First release: device / EBS limit view, processes, mysqld threads,
  InnoDB metrics, findings, batch TSV/JSON and --snapshot output.
