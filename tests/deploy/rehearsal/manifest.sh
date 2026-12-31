#!/usr/bin/env bash
# Writes a manifest of a folder or a Docker volume: one line per entry with
# its path, type, mode, owner, size and modification time in nanoseconds,
# then the SHA-256 of every file, so any write, rename, chmod or touch shows
# in a diff of two manifests.
#
#   manifest.sh DIR              a folder on this machine
#   manifest.sh --volume NAME    a Docker volume, read through a pinned
#                                helper image with no network
#   manifest.sh --diff A B       compare two saved manifests (exit 1 when
#                                they differ)
#
# The helper image is the PostgreSQL image already pinned by digest in
# docker-compose.postgres.yml, so the manifest needs nothing new pulled.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../../.." && pwd)

# The listing: GNU find, so it runs the same on the host and in the helper.
# shellcheck disable=SC2016
listing='find . -printf "%p %y %m %U:%G %s %TY-%Tm-%TdT%TH:%TM:%TS\n" | LC_ALL=C sort && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum'

helper_image() {
  sed -n 's/^ *image: *\(postgres:[^ ]*@sha256:[0-9a-f]*\).*/\1/p' "$root/docker-compose.postgres.yml"
}

case ${1:-} in
  --volume)
    [[ -n ${2:-} ]] || { echo "usage: manifest.sh --volume NAME" >&2; exit 2; }
    docker volume inspect "$2" >/dev/null
    docker run --rm --network none -v "$2:/m:ro" -w /m --entrypoint sh "$(helper_image)" -c "$listing"
    ;;
  --diff)
    [[ -n ${2:-} && -n ${3:-} ]] || { echo "usage: manifest.sh --diff A B" >&2; exit 2; }
    diff -u "$2" "$3"
    ;;
  '' | -h | --help)
    sed -n '2,15p' "$0"
    [[ -n ${1:-} ]] || exit 2
    ;;
  *)
    [[ -d $1 ]] || { echo "manifest.sh: $1 is not a folder" >&2; exit 2; }
    (cd "$1" && sh -c "$listing")
    ;;
esac
