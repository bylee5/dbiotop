#!/usr/bin/env bash
# dbiotop RPM 을 Amazon Linux 2023 Docker 컨테이너에서 만든다.
#
#   packaging/rpm/build.sh            # 버전: cmd/dbiotop/main.go 의 version
#   VERSION=0.1.1 packaging/rpm/build.sh
#
# 결과:
#   dist/dbiotop-<version>-1.amzn2023.x86_64.rpm
#   dist/dbiotop-<version>-linux-amd64.tar.gz
#   dist/SHA256SUMS
# 필요: docker (인터넷 연결: amazonlinux 이미지, dnf).
# Go 가 PATH 에 있으면 그것으로, 없으면 golang 컨테이너로 바이너리를 빌드한다.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IMAGE="${AL2023_IMAGE:-amazonlinux:2023}"
GO_IMAGE="${GO_IMAGE:-golang:1.27}"
VERSION="${VERSION:-$(sed -n 's/^var version = "\(.*\)"/\1/p' "$ROOT/cmd/dbiotop/main.go")}"
[ -n "$VERSION" ] || { echo "version not found" >&2; exit 1; }
# Git Bash 에서 /src 같은 경로가 Windows 경로로 바뀌지 않게 한다.
export MSYS_NO_PATHCONV=1

echo "==> dbiotop $VERSION: static linux/amd64 binary"
LDFLAGS="-s -w -X main.version=$VERSION"
if command -v go >/dev/null 2>&1; then
    (cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o bin/dbiotop ./cmd/dbiotop)
else
    docker run --rm -v "$ROOT:/src" -w /src -e CGO_ENABLED=0 -e GOOS=linux -e GOARCH=amd64 "$GO_IMAGE" \
        go build -buildvcs=false -trimpath -ldflags "$LDFLAGS" -o bin/dbiotop ./cmd/dbiotop
fi

mkdir -p "$ROOT/dist"
rm -f "$ROOT/dist/dbiotop-$VERSION"-* "$ROOT/dist/SHA256SUMS"

echo "==> rpmbuild in $IMAGE"
docker run --rm \
    -v "$ROOT:/src:ro" -v "$ROOT/dist:/out" \
    -e VERSION="$VERSION" -e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" \
    "$IMAGE" bash -euo pipefail -c '
dnf install -y -q rpm-build tar gzip >/dev/null
rpmbuild -bb --quiet \
    --define "_topdir /build/rpm" \
    --define "pkg_version $VERSION" \
    --define "_srcdir /src" \
    /src/packaging/rpm/dbiotop.spec
RPM=$(ls /build/rpm/RPMS/x86_64/*.rpm)
cp "$RPM" /out/

# 설치 확인: 깨끗한 컨테이너에 설치해 실행해 본다.
dnf install -y -q "$RPM" >/dev/null
dbiotop --version
rpm -ql dbiotop

# rpm 을 쓰지 않는 환경용 tar.gz
STAGE=/build/dbiotop-$VERSION-linux-amd64
mkdir -p "$STAGE"
cp /src/bin/dbiotop /src/README.md /src/LICENSE /src/dbiotop.conf.example "$STAGE/"
tar -C /build -czf "/out/dbiotop-$VERSION-linux-amd64.tar.gz" "dbiotop-$VERSION-linux-amd64"

cd /out && sha256sum "$(basename "$RPM")" "dbiotop-$VERSION-linux-amd64.tar.gz" > SHA256SUMS
chown "$HOST_UID:$HOST_GID" /out/* 2>/dev/null || true
ls -l /out
'
