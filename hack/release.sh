#!/usr/bin/env bash
# Build the release binaries for tag <tag> and upload them to its GitHub release:
#
#   hack/release.sh <tag> [--dry-run]
#
# For linux and darwin on amd64 and arm64: a static binary reporting the tag without its v, packed
# with README.md (and LICENSE, if there is one) as dist/rotor_<version>_<os>_<arch>.tar.gz, then
# dist/checksums.txt (sha256). --dry-run stops before uploading. The upload needs gh and GH_TOKEN,
# and a v<x.y.z> tag. Run by release-please.yml when it creates a release, and by release.yml to
# re-run a failed build.

# shellcheck source=hack/tools.sh
source "$(dirname "${BASH_SOURCE[0]}")/tools.sh"

usage="usage: $0 <tag> [--dry-run]"
tag="${1:-}"
[ -n "${tag}" ] || die "${usage}"
[[ "${tag}" == v* ]] || die "tag ${tag}: want v<version>"
dry_run=false
case "${2:-}" in
  "") ;;
  --dry-run) dry_run=true ;;
  *) die "${usage}" ;;
esac
(($# <= 2)) || die "${usage}"
# A real release's tag is v<x.y.z> (release-please); a dry run builds any v<version>.
"${dry_run}" || [[ "${tag}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "tag ${tag}: want v<x.y.z> to upload"
version="${tag#v}"

require_tools go tar gzip sha256sum
"${dry_run}" || require_tools gh

cd "${REPO_ROOT}"
rm -rf dist
mkdir -p dist
stage="$(mktemp -d)"
trap 'rm -rf "${stage}"' EXIT

docs=(README.md)
[ -f LICENSE ] && docs+=(LICENSE)

for os in linux darwin; do
  for arch in amd64 arm64; do
    name="rotor_${version}_${os}_${arch}"
    mkdir -p "${stage}/${name}"
    GOOS="${os}" GOARCH="${arch}" "${REPO_ROOT}/hack/build.sh" --version "${version}" --out "${stage}/${name}/rotor"
    cp "${docs[@]}" "${stage}/${name}/"
    # Reproducible archives: fixed order, owner and mtime.
    tar --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 \
      -C "${stage}/${name}" -cf - rotor "${docs[@]}" | gzip -n >"dist/${name}.tar.gz"
  done
done

(cd dist && sha256sum ./*.tar.gz | sed 's| \./| |' >checksums.txt)
log "built: $(cd dist && echo *)"

if "${dry_run}"; then
  log "dry run: not uploading to release ${tag}"
  exit 0
fi
log "uploading to release ${tag}"
gh release upload "${tag}" dist/* --clobber
