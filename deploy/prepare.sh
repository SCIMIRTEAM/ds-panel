#!/bin/sh
# Only the explicit, non-logging setup container may generate the DB secret.
set -eu
umask 077
if [ "$#" -ne 1 ] || { [ "$1" != bootstrap ] && [ ! -t 1 ]; }; then
  echo "Run setup interactively with init or reissue-code." >&2
  exit 1
fi
case "$1" in
  init|bootstrap)
    if [ -e "$DS_KEY_FILE" ] || [ -n "$(ls -A "$DS_DATA_DIR")" ]; then
      echo "Existing installation data. Initialization refused." >&2
      exit 1
    fi
    set -C
    for path in /srv/db-admin/password /srv/db-auth/migration /srv/db-auth/runtime; do
      if [ -e "$path" ]; then
        echo "Database credentials already exist. Inspect the original volumes." >&2
        exit 1
      fi
      secret=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
      [ "${#secret}" -eq 64 ]
      printf '%s\n' "$secret" > "$path"
      unset secret
      chmod 0400 "$path"
    done
    ;;
  reissue-code) ;;
  *) exit 1 ;;
esac
if [ "$1" = bootstrap ]; then
  exec ds-panel init >/dev/null
fi
exec ds-panel "$1"
