#!/usr/bin/env bash
# Install spark + spark-core next to each other (spark locates its helper).
# Usage: ./install.sh [--prefix DIR]     (default PREFIX=$HOME/.local/bin)
set -euo pipefail

PREFIX="${PREFIX:-$HOME/.local/bin}"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --prefix) PREFIX="$2"; shift 2 ;;
    -h|--help) echo "usage: install.sh [--prefix DIR]"; exit 0 ;;
    *) echo "install.sh: unknown argument: $1" >&2; exit 2 ;;
  esac
done

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
for bin in spark spark-core; do
  if [[ ! -x "$DIR/$bin" ]]; then
    echo "install.sh: $DIR/$bin missing or not executable — run 'make build' (or extract the release tarball) first" >&2
    exit 1
  fi
done

mkdir -p "$PREFIX"
install -m 0755 "$DIR/spark" "$DIR/spark-core" "$PREFIX/"
echo "installed spark + spark-core to $PREFIX"
case ":$PATH:" in
  *":$PREFIX:"*) ;;
  *) echo "note: $PREFIX is not on your PATH — add it, e.g. export PATH=\"$PREFIX:\$PATH\"" ;;
esac
"$PREFIX/spark" version
