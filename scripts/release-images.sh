#!/usr/bin/env bash
# Build the container images of a release and add them to the release files (ADR-0137). The release workflow calls
# this script after the archives are made and tried (scripts/release-build.sh, scripts/release-smoke.sh), so that a
# person can take the image from the release as a file, check it with the same SHA256SUMS as the archives and carry it
# into a network with no internet (docs/guides/install-on-kubernetes.md).
#
#   scripts/release-images.sh <folder with the archives and SHA256SUMS>
#
# The folder is what scripts/release-build.sh wrote: exactly one praxium_<version>_linux_amd64.tar.gz and one
# praxium_<version>_linux_arm64.tar.gz of the same version (the other archives are left alone) and SHA256SUMS. For each of
# the two archives the script runs scripts/build-image.sh with podman (no network; it checks the archive against
# SHA256SUMS first), which saves an OCI archive into the folder:
#   praxium-image_<version>_linux_amd64.tar
#   praxium-image_<version>_linux_arm64.tar
# and then adds one `sha256  name` line for each to SHA256SUMS (the lines stay in the order of the names). The local
# names of the images are praxium:<version>-amd64 and praxium:<version>-arm64, so that neither build takes the name of the
# other; they stay in the local store of podman.
#
# The amd64 image is run once with no network: `podman run --rm --network none <image> version` must print the line
# `praxium <version>`, the version of its archive. So the machine that builds must be an amd64 machine. The arm64 image
# is not run: that machine has no emulator for it. It needs none to build the image either, because the Containerfile has
# no RUN: the build only copies the files of the archive into an image on scratch (ADR-0136).
#
# Nothing is skipped. No podman, a podman that does not answer, no archive or a second one for a platform, archives of
# two versions, a file or a line of SHA256SUMS of that name already there, a build that fails, an image file that is
# empty and a version that differs all end the script with 1, and so there is no release. SHA256SUMS is changed only as
# the last step, in one move, and the image files that the script made are removed when it fails, so a failed run
# leaves the folder as it was. Nothing is pushed to a registry and nothing is signed.
#
# Exit codes: 0 the images are built and added, 1 failed, 2 the command line is wrong.
# Needs: bash, GNU tar, sha256sum, awk, and podman that answers (podman info). The temporary file of this script is made
# beside SHA256SUMS, so that it can take the place of it in one move, and is removed when the script ends (ADR-0036);
# scripts/build-image.sh makes and removes its own in TMPDIR.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fail() { echo "release-images: $*" >&2; exit 1; }

dir=""
while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help) sed -n '2,/^set -euo/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) echo "release-images: unknown argument: $1" >&2; exit 2 ;;
    *) [ -z "$dir" ] || { echo "release-images: only one folder is expected (see --help)" >&2; exit 2; }
       dir="$1"; shift ;;
  esac
done
[ -n "$dir" ] || { echo "release-images: the folder of the release files is required (see --help)" >&2; exit 2; }

[ -d "$dir" ] || fail "$dir is not a folder"
dir="$(cd "$dir" && pwd)"
sums="$dir/SHA256SUMS"
[ -f "$sums" ] || fail "$dir has no SHA256SUMS: make the release files with scripts/release-build.sh first"

# The two Linux archives: one of each platform, one version.
shopt -s nullglob
amd64_found=("$dir"/praxium_*_linux_amd64.tar.gz)
arm64_found=("$dir"/praxium_*_linux_arm64.tar.gz)
shopt -u nullglob
[ "${#amd64_found[@]}" -eq 1 ] || fail "$dir must hold one praxium_<version>_linux_amd64.tar.gz (it holds ${#amd64_found[@]})"
[ "${#arm64_found[@]}" -eq 1 ] || fail "$dir must hold one praxium_<version>_linux_arm64.tar.gz (it holds ${#arm64_found[@]})"
amd64_archive="${amd64_found[0]}"
arm64_archive="${arm64_found[0]}"
[[ "$(basename "$amd64_archive")" =~ ^praxium_(.+)_linux_amd64\.tar\.gz$ ]] || fail "$amd64_archive has no version in its name"
version="${BASH_REMATCH[1]}"
[[ "$(basename "$arm64_archive")" =~ ^praxium_(.+)_linux_arm64\.tar\.gz$ ]] || fail "$arm64_archive has no version in its name"
[ "${BASH_REMATCH[1]}" = "$version" ] || fail "the archives are of two versions: $version (amd64) and ${BASH_REMATCH[1]} (arm64)"
semver='^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$'
[[ "$version" =~ $semver ]] || fail "the version '$version' in the names of the archives is not semantic versioning"

# The files of the images may not be there, in the folder or in the sums: the script makes them, it does not replace them.
amd64_image="praxium-image_${version}_linux_amd64.tar"
arm64_image="praxium-image_${version}_linux_arm64.tar"
listed() { awk -v n="$1" '$2 == n || $2 == "*" n { found = 1 } END { exit !found }' "$sums"; }
for image in "$amd64_image" "$arm64_image"; do
  if [ -e "$dir/$image" ] || [ -L "$dir/$image" ]; then fail "$dir/$image is there already; remove it first"; fi
  if listed "$image"; then fail "$sums lists $image already"; fi
done

# podman is what the release uses. Without it there are no images, and so no release.
command -v podman >/dev/null 2>&1 && podman info >/dev/null 2>&1 \
  || fail "podman does not work here (is it installed, and does 'podman info' answer?): the images cannot be built, and a release is not made without them"

made=()
joined=""
finished=0
cleanup() {
  [ -z "$joined" ] || rm -f "$joined"
  if [ "$finished" = 0 ]; then
    for file in ${made[@]+"${made[@]}"}; do rm -f "$file"; done
  fi
}
trap cleanup EXIT

# build_image <arch> <archive> <image file>: the file is absent (checked above), so whatever is there afterwards is ours.
build_image() {
  local arch="$1" archive="$2" file="$3"
  made+=("$file")
  "$root/scripts/build-image.sh" --archive "$archive" --out "$file" --tag "praxium:$version-$arch" --tool podman \
    || fail "scripts/build-image.sh failed for $(basename "$archive")"
  [ -s "$file" ] || fail "scripts/build-image.sh saved no image to $file"
}

build_image amd64 "$amd64_archive" "$dir/$amd64_image"

# The one image that can be run here must be the program of its archive.
shown="$(podman run --rm --network none "praxium:$version-amd64" version)" \
  || fail "the amd64 image does not run (podman run praxium:$version-amd64 version failed)"
grep -qxF "praxium $version" <<< "$shown" \
  || fail "the amd64 image reports '${shown%%$'\n'*}', not 'praxium $version'"
echo "release-images: the amd64 image reports praxium $version"

build_image arm64 "$arm64_archive" "$dir/$arm64_image"
echo "release-images: the arm64 image is built and not run (no emulator here)"

# The last step: the lines of the two files join SHA256SUMS in one move, in the order of the names.
lines="$(cd "$dir" && sha256sum "$amd64_image" "$arm64_image")"
joined="$(mktemp "$dir/.SHA256SUMS.XXXXXX")"
{ awk 1 "$sums"; printf '%s\n' "$lines"; } | LC_ALL=C sort -k2 > "$joined"
chmod 644 "$joined"
mv -f "$joined" "$sums"
joined=""
finished=1

echo "release-images: added to $sums:"
printf '%s\n' "$lines" | sed 's/^/  /'
