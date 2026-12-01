#!/usr/bin/env bash
# Build the container image of praxium from a release archive and save it as one file (ADR-0136), so that it can be
# carried into a network with no internet and loaded into the registry there (docs/guides/install-on-kubernetes.md).
#
#   scripts/build-image.sh --archive praxium_0.1.0_linux_amd64.tar.gz
#   scripts/build-image.sh --archive A --out image.tar --tag registry.example.test/praxium:0.1.0 --tool podman
#
# The archive is a release file made by scripts/release-build.sh (praxium_<version>_linux_<arch>.tar.gz). It is
# checked against SHA256SUMS when that file lies next to it, and it must hold exactly the program and the three
# license files. The image is built from the Containerfile at the root of the repository on top of scratch, with no
# network at all (--network none), so the same archive gives the same image on a machine with no internet.
#
#   --archive FILE   the release archive for linux (amd64 or arm64). Required.
#   --out FILE       where to save the image (default praxium-image_<version>_linux_<arch>.tar in this folder).
#                    The file must not be there.
#   --tag NAME:TAG   the name of the image in the local store (default praxium:<version>).
#   --tool NAME      podman or docker (default: the first one that works here: podman, then docker).
#
# With podman the file is an OCI archive (podman save --format oci-archive); with docker it is what docker save writes.
# Both can be read by "podman load", "skopeo copy" and, for docker's, "docker load". When neither tool works here
# (not installed, or the docker daemon is not running) the script says so and ends: build the image on a machine that has one,
# the archive is all it needs.
#
# Exit codes: 0 built and saved, 1 failed, 2 the command line is wrong.
# Needs: bash, GNU tar, sha256sum, and podman or docker. Temporary files are made in a folder of this script's own
# and removed when it ends (ADR-0036).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

archive=""
out=""
tag=""
tool=""
while [ $# -gt 0 ]; do
  case "$1" in
    --archive) archive="${2:?--archive needs a file}"; shift 2 ;;
    --out) out="${2:?--out needs a file}"; shift 2 ;;
    --tag) tag="${2:?--tag needs a name}"; shift 2 ;;
    --tool) tool="${2:?--tool needs podman or docker}"; shift 2 ;;
    -h|--help) sed -n '2,/^set -euo/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "build-image: unknown argument: $1" >&2; exit 2 ;;
  esac
done

fail() { echo "build-image: $*" >&2; exit 1; }

[ -n "$archive" ] || { echo "build-image: --archive is required (see --help)" >&2; exit 2; }
case "$tool" in ""|podman|docker) ;; *) echo "build-image: --tool is podman or docker" >&2; exit 2 ;; esac

[ -f "$archive" ] || fail "$archive is not a file"
name="$(basename "$archive")"
re='^praxium_(.+)_linux_(amd64|arm64)\.tar\.gz$'
[[ "$name" =~ $re ]] || fail "$name is not a release archive for linux (praxium_<version>_linux_amd64.tar.gz or _arm64)"
version="${BASH_REMATCH[1]}"
arch="${BASH_REMATCH[2]}"
semver='^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$'
[[ "$version" =~ $semver ]] || fail "the version '$version' in the file name is not semantic versioning"
base="${name%.tar.gz}"
[ -n "$tag" ] || tag="praxium:$version"
[ -n "$out" ] || out="praxium-image_${version}_linux_${arch}.tar"
[ ! -e "$out" ] || fail "$out is there already; give another --out or remove it"

# A container tool that works here: it is installed and answers (the docker command with no daemon behind it does not).
usable() { command -v "$1" >/dev/null 2>&1 && "$1" info >/dev/null 2>&1; }
if [ -n "$tool" ]; then
  usable "$tool" || fail "$tool does not work here (is it installed, and is its service running?)"
else
  for candidate in podman docker; do
    if usable "$candidate"; then tool="$candidate"; break; fi
  done
  [ -n "$tool" ] || fail "no container tool works here: neither podman nor docker answers. Build the image on a machine that has one (the release archive is all the script needs)"
fi

# The archive is what the release made: checked against its sums when they are next to it.
sums="$(dirname "$archive")/SHA256SUMS"
if [ -f "$sums" ]; then
  line="$(grep -F " $name" "$sums" | grep -E "^[0-9a-f]{64}  ${name}\$" || true)"
  [ -n "$line" ] || fail "$name is not listed in $sums"
  (cd "$(dirname "$archive")" && printf '%s\n' "$line" | sha256sum -c --status -) || fail "$name does not match $sums"
else
  echo "build-image: no SHA256SUMS next to the archive, so it is not checked" >&2
fi

# Only the program and the three license files, as plain files, under one folder of the archive's own name.
listing="$(tar -tvzf "$archive")" || fail "$name cannot be read as a tar.gz archive"
want=("$base/praxium" "$base/LICENSE" "$base/NOTICE" "$base/THIRD_PARTY_NOTICES.md")
got="$(printf '%s\n' "$listing" | awk '{ if (substr($1, 1, 1) != "-") print "not-a-plain-file"; else print $NF }' | LC_ALL=C sort)"
expected="$(printf '%s\n' "${want[@]}" | LC_ALL=C sort)"
[ "$got" = "$expected" ] || fail "$name must hold exactly: ${want[*]} (plain files)"

stage="$(mktemp -d "${TMPDIR:-/tmp}/praxium-image.XXXXXX")"
cleanup() { rm -rf "$stage"; }
trap cleanup EXIT

tar -xzf "$archive" -C "$stage" --strip-components=1 --no-same-owner --no-same-permissions
chmod 555 "$stage/praxium"
chmod 444 "$stage/LICENSE" "$stage/NOTICE" "$stage/THIRD_PARTY_NOTICES.md"

echo "build-image: building $tag for linux/$arch with $tool (no network)"
"$tool" build --network none --platform "linux/$arch" --build-arg "VERSION=$version" \
  --file "$root/Containerfile" --tag "$tag" "$stage"

if [ "$tool" = podman ]; then
  podman save --format oci-archive --output "$out" "$tag"
  format="oci-archive"
else
  docker save --output "$out" "$tag"
  format="docker-archive"
fi

sum="$(sha256sum "$out" | awk '{print $1}')"
echo "build-image: saved $tag to $out ($format)"
echo "  sha256  $sum"
echo "In the network that has the registry, load the file and push it:"
if [ "$tool" = podman ]; then
  echo "  skopeo copy oci-archive:$out docker://REGISTRY/NAME:$version"
  echo "  (or: podman load -i $out, then podman tag and podman push)"
else
  echo "  skopeo copy docker-archive:$out docker://REGISTRY/NAME:$version"
  echo "  (or: docker load -i $out, then docker tag and docker push)"
fi
