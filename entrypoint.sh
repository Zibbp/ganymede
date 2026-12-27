#!/bin/bash
set -euo pipefail

PUID=${PUID:-911}
PGID=${PGID:-911}

validate_id() {
  local name="$1" value="$2"
  case "$value" in
    ''|*[!0-9]*)
      echo "ERROR: $name must be a non-negative numeric ID, got '$value'" >&2
      exit 1
      ;;
  esac
}

validate_id PUID "$PUID"
validate_id PGID "$PGID"

validate_dir() {
  local name="$1" value="$2" resolved
  case "$value" in
    ''|'/'|'.'|'..')
      echo "ERROR: $name must be a dedicated directory, got '$value'" >&2
      exit 1
      ;;
  esac
  if ! resolved="$(realpath -m -- "$value")" || [ -z "$resolved" ] || [ "$resolved" = "/" ]; then
    echo "ERROR: $name must resolve to a dedicated directory, got '$value'" >&2
    exit 1
  fi
  printf -v "$3" '%s' "$resolved"
}

groupmod -o -g "$PGID" abc
usermod -o -u "$PUID" abc

echo "
-------------------------------------
User uid:    $(id -u abc)
User gid:    $(id -g abc)
-------------------------------------
"

# define default directories
LOGS_DIR=${LOGS_DIR:-"/data/logs"}
CONFIG_DIR=${CONFIG_DIR:-"/data/config"}
VIDEOS_DIR=${VIDEOS_DIR:-"/data/videos"}
TEMP_DIR=${TEMP_DIR:-"/data/temp"}
SKIP_CHOWN=${SKIP_CHOWN:-false}

validate_dir LOGS_DIR "$LOGS_DIR" LOGS_DIR
validate_dir CONFIG_DIR "$CONFIG_DIR" CONFIG_DIR
validate_dir VIDEOS_DIR "$VIDEOS_DIR" VIDEOS_DIR
validate_dir TEMP_DIR "$TEMP_DIR" TEMP_DIR

mkdir -p "$LOGS_DIR" "$CONFIG_DIR" "$VIDEOS_DIR" "$TEMP_DIR"

# set permissions
# SKIP_CHOWN can be set to true to skip this, useful for network storage (NFS/SMB)
# that does not support chown or POSIX permissions
if [ "${SKIP_CHOWN}" != "true" ]; then
  chown -R abc:abc "$LOGS_DIR"
  chown -R abc:abc "$CONFIG_DIR"
  chown -R abc:abc "$TEMP_DIR"
  chown abc:abc "$VIDEOS_DIR"
else
  echo "Skipping chown because SKIP_CHOWN=true"
fi

# fonts
mkdir -p /var/cache/fontconfig
chown abc:abc /var/cache/fontconfig
gosu abc fc-cache -f

# dotnet envs
export DOTNET_BUNDLE_EXTRACT_BASE_DIR=/tmp
export FONTCONFIG_CACHE=/var/cache/fontconfig

# start applications
exec /usr/bin/supervisord -c /opt/app/supervisord.conf
