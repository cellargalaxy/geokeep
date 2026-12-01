#!/usr/bin/env bash

while [[ $# -gt 0 ]]; do
  case "$1" in
    -s|--server_name|--server-name) server_name="$2"; shift 2 ;;
    -p|--listen_port|--listen-port|--port) listen_port="$2"; shift 2 ;;
    -r|--resource) resource="$2"; shift 2 ;;
    -t|-z|--tz|--timezone) timezone="$2"; shift 2 ;;
    -u|--user) user="$2"; shift 2 ;;
    --uid) host_uid="$2"; shift 2 ;;
    --gid) host_gid="$2"; shift 2 ;;
    -h|--help)
      echo "Usage: $0 [OPTIONS]"
      echo "  -s, --server_name <name>      Container name (default: geokeep)"
      echo "  -p, --listen_port <host:port> Listen port (default: 127.0.0.1:7675)"
      echo "  -r, --resource <path|volume>  Resource mount path or volume (default: <server_name>_resource)"
      echo "  -t, --timezone <tz>           Container timezone (default: Asia/Shanghai)"
      echo "  -u, --user <uid[:gid]>        User and group UID:GID"
      exit 0
      ;;
    *) shift ;;
  esac
done

server_name="${server_name:-geokeep}"
listen_port="${listen_port:-127.0.0.1:7675}"
default_resource="${server_name}_resource"
if [[ -z "$resource" ]]; then
  read -r -p "Enter /resource mount path or volume (default: ${default_resource}): " input_resource || true
  input_resource="${input_resource#"${input_resource%%[![:space:]]*}"}"
  input_resource="${input_resource%"${input_resource##*[![:space:]]}"}"
  resource="${input_resource:-$default_resource}"
fi
timezone="${timezone:-Asia/Shanghai}"

default_uid="${SUDO_UID:-$(id -u)}"
default_gid="${SUDO_GID:-$(id -g)}"
host_uid="${host_uid:-$default_uid}"
host_gid="${host_gid:-$default_gid}"
if [[ -n "$user" ]]; then
  if [[ "$user" == *:* ]]; then
    host_uid="${user%%:*}"
    host_gid="${user##*:}"
  else
    host_uid="$user"
  fi
fi

if [[ "$resource" == "~" ]]; then
  resource="$HOME"
elif [[ "$resource" == "~/"* ]]; then
  resource="${HOME}/${resource#\~/}"
fi

docker volume create log >/dev/null
if [[ "$resource" == */* || "$resource" == "." || "$resource" == ".." ]]; then
  mkdir -p "$resource" || exit 1
  resource="$(cd "$resource" && pwd)" || exit 1
  chown -R "$host_uid:$host_gid" "$resource" 2>/dev/null || true
else
  docker volume create "$resource" >/dev/null
fi

build_args=()
for var in http_proxy https_proxy no_proxy HTTP_PROXY HTTPS_PROXY NO_PROXY GOPROXY; do
  if [ -n "${!var:-}" ]; then
    build_args+=(--build-arg "$var=${!var}")
  fi
done
if [ -n "${BUILD_MODE:-}" ]; then
  build_args+=(--build-arg "BUILD_MODE=${BUILD_MODE}")
elif [ -f ./geokeep ] && [ -s ./geokeep ]; then
  echo "Found prebuilt binary ./geokeep, skipping frontend and Go build"
  build_args+=(--build-arg BUILD_MODE=prebuilt)
fi

docker stop "$server_name" 2>/dev/null || true
docker rm "$server_name" 2>/dev/null || true
docker build \
  --network=host \
  "${build_args[@]}" \
  --build-arg TZ="$timezone" \
  --build-arg UID="$host_uid" \
  --build-arg GID="$host_gid" \
  -t "$server_name" . || exit 1

docker run -d \
  --restart=always \
  --name "$server_name" \
  --user "$host_uid:$host_gid" \
  -v log:/log \
  -v "$resource":/resource \
  -p "$listen_port:7675" \
  -e server_name="$server_name" \
  -e TZ="$timezone" \
  "$server_name"

echo "all finish: $server_name ($listen_port)"
