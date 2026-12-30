#!/bin/sh
# Installs the latest gate into ~/.local/bin, or GATE_INSTALL_DIR if that's set.
set -eu

main() {
  from="${GATE_DOWNLOADS:-https://github.com/felixyeboah/gate/releases/latest/download}"
  to="${GATE_INSTALL_DIR:-$HOME/.local/bin}"
  case "$(uname -s)" in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) fail "gate runs on macOS and Linux only" ;;
  esac
  case "$(uname -m)" in
    arm64 | aarch64) cpu=arm64 ;;
    x86_64 | amd64) cpu=amd64 ;;
    *) fail "there's no gate for $(uname -m)" ;;
  esac
  name="gate-$os-$cpu"
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL -o "$tmp/$name" "$from/$name" || fail "couldn't download $from/$name"
  curl -fsSL -o "$tmp/checksums.txt" "$from/checksums.txt" || fail "couldn't download $from/checksums.txt"
  want="$(awk -v name="$name" '$2 == name { print $1 }' "$tmp/checksums.txt")"
  if command -v sha256sum >/dev/null; then
    got="$(sha256sum "$tmp/$name")"
  else
    got="$(shasum -a 256 "$tmp/$name")"
  fi
  [ -n "$want" ] && [ "${got%% *}" = "$want" ] || fail "the download doesn't match its checksum"
  chmod 755 "$tmp/$name"
  mkdir -p "$to"
  mv -f "$tmp/$name" "$to/gate"
  echo "installed gate $("$to/gate" --version) in $to"
  case ":$PATH:" in
    *":$to:"*) ;;
    *) echo "add it to your PATH: export PATH=\"$to:\$PATH\"" ;;
  esac
}

fail() {
  echo "install: $1" >&2
  exit 1
}

main
