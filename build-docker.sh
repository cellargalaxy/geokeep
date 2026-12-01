#!/usr/bin/env bash

repo_root="$(cd "$(dirname "$0")" && pwd)"
output="$repo_root"
tag="geokeep-builder"

case "$(uname -m)" in
  x86_64|amd64) goarch="amd64" ;;
  aarch64|arm64) goarch="arm64" ;;
  *) goarch="amd64" ;;
esac

while [[ $# -gt 0 ]]; do
  case "$1" in
    -o|--output)
      output="$2"
      shift 2
      ;;
    -a|--arch|--goarch)
      goarch="$2"
      shift 2
      ;;
    -h|--help)
      echo "Usage: $0 [OPTIONS]"
      echo "  -o, --output <dir>    Output directory for compiled binary (default: repo root)"
      echo "  -a, --arch <goarch>   Target GOARCH (default: $goarch)"
      exit 0
      ;;
    *)
      shift
      ;;
  esac
done

mkdir -p "$output"
output="$(cd "$output" && pwd)"

tmp_binary=""
if [ -s "$repo_root/geokeep" ]; then
  tmp_binary="$repo_root/.geokeep.bak.$$"
  mv "$repo_root/geokeep" "$tmp_binary"
fi

build_ok=""
cleanup() {
  if [ -z "$tmp_binary" ]; then
    return
  fi
  if [ -n "$build_ok" ] && [ "$output/geokeep" = "$repo_root/geokeep" ]; then
    rm -f "$tmp_binary"
  else
    mv "$tmp_binary" "$repo_root/geokeep" 2>/dev/null
  fi
}
trap cleanup EXIT

build_args=()
for var in http_proxy https_proxy no_proxy HTTP_PROXY HTTPS_PROXY NO_PROXY GOPROXY; do
  if [ -n "${!var:-}" ]; then
    build_args+=(--build-arg "$var=${!var}")
  fi
done

docker build --network=host --target builder --platform "linux/$goarch" "${build_args[@]}" -t "$tag" "$repo_root" || exit 1
container="geokeep-builder-tmp-$$"
docker create --name "$container" "$tag" >/dev/null || exit 1
docker cp "$container:/geokeep" "$output/geokeep" || exit 1
docker rm "$container" >/dev/null

build_ok=1
chmod +x "$output/geokeep"
echo "all finish: $output/geokeep"
