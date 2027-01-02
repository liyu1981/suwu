#!/usr/bin/env bash
# Fetch the pinned herdr-core archive for a target into pkg/herdr/assets/, where
# a `-tags hcbin` build embeds it so `suwu hc` (and the Baikal tile) work on a
# machine that never installed herdr-core.
#
#   scripts/fetch-herdr-core.sh [--goos linux] [--goarch amd64|arm64] [--force]
#
# The version, URL and sha256 come from tools/catalog.json (entry herdr-core) —
# the same file the tools installer and the herdr runtime read, so the engine a
# release embeds can never drift from the tool the settings page installs.
# Nothing is downloaded twice unless --force is given. The output directory is
# gitignored: each release artifact carries the archive for its own platform
# only.
#
# Windows targets are the exception: upstream ships a zip there
# (herdr-core-windows-x86_64.zip), so the zip is downloaded and checksum-
# verified, then repackaged into the same herdr-core.tar.gz name (member
# layout preserved: herdr-core.exe + conpty/…). The embed path only ever
# sees a tar.gz; pkg/herdr/bin.go also accepts zips directly for the
# download-fallback path. Repackaged output cannot be sha-matched against
# the source, so zip targets always re-fetch unless --force is off and the
# output is absent.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

CATALOG="tools/catalog.json"
OUT="pkg/herdr/assets/herdr-core.tar.gz"

GOOS="$(go env GOOS)"
GOARCH="$(go env GOARCH)"
FORCE=0

while [ $# -gt 0 ]; do
  case "$1" in
    --goos) GOOS="$2"; shift 2 ;;
    --goarch) GOARCH="$2"; shift 2 ;;
    --force) FORCE=1; shift ;;
    -h|--help) sed -n '2,22p' "$0"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

TARGET="$GOOS-$GOARCH"

read_catalog() {
  python3 - "$ROOT/$CATALOG" "$TARGET" <<'PY'
import json, sys
catalog, target = sys.argv[1:3]
data = json.load(open(catalog))
tool = next((t for t in data["tools"] if t["name"] == "herdr-core"), None)
if tool is None:
    sys.exit("tools/catalog.json has no herdr-core entry")
platform = tool["platforms"].get(target)
if platform is None:
    sys.exit(f"no pinned herdr-core build for {target}")
print(platform["url"])
print(platform["sha256"])
print(tool["version"])
print(platform["archive"])
PY
}

mapfile -t INFO < <(read_catalog)
URL="${INFO[0]}"
SHA="${INFO[1]}"
VERSION="${INFO[2]}"
ARCHIVE="${INFO[3]}"

# The tar.gz short-circuit compares the output's own checksum; a repackaged
# zip has a different checksum, so zip targets skip it and always re-fetch.
if [ "$ARCHIVE" != "zip" ] && [ -f "$OUT" ] && [ "$FORCE" = 0 ]; then
  have=$(sha256sum "$OUT" 2>/dev/null | cut -d' ' -f1 || shasum -a 256 "$OUT" | cut -d' ' -f1)
  if [ "$have" = "$SHA" ]; then
    echo "herdr-core $VERSION ($TARGET) already fetched"
    exit 0
  fi
fi

mkdir -p "$(dirname "$OUT")"
tmp="$(mktemp "${TMPDIR:-/tmp}/herdr-core.XXXXXX")"
trap 'rm -f "$tmp"' EXIT
echo "fetching herdr-core $VERSION ($TARGET)"
curl -fsSL --max-time 180 "$URL" -o "$tmp"
got=$(sha256sum "$tmp" 2>/dev/null | cut -d' ' -f1 || shasum -a 256 "$tmp" | cut -d' ' -f1)
if [ "$got" != "$SHA" ]; then
  echo "checksum mismatch for $URL" >&2
  echo "  want $SHA" >&2
  echo "  got  $got" >&2
  exit 1
fi
if [ "$ARCHIVE" = "zip" ]; then
  # Repackage the zip into the tar.gz the embed path expects: member names
  # preserved, .exe at 0755 and everything else 0644, mtimes zeroed so the
  # output is reproducible.
  echo "repackaging zip -> tar.gz"
  python3 - "$tmp" "$OUT" <<'PY'
import io, sys, tarfile, zipfile
zip_path, out_path = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(zip_path) as zf, tarfile.open(out_path, "w:gz") as tf:
    for info in zf.infolist():
        if info.is_dir():
            continue
        data = zf.read(info)
        ti = tarfile.TarInfo(name=info.filename)
        ti.size = len(data)
        ti.mtime = 0
        ti.mode = 0o755 if info.filename.lower().endswith(".exe") else 0o644
        tf.addfile(ti, io.BytesIO(data))
PY
else
  mv "$tmp" "$OUT"
fi
echo "herdr-core $VERSION ($TARGET) -> $OUT"