#!/bin/sh
# Example OP_CREDSTORE_CMD program for the macOS Keychain.
# Called as: security.sh get|put|delete <service> <account>. The value arrives on stdin (put) and leaves on stdout (get).
# put feeds `security -i` on stdin, so the value stays out of argv.
set -eu
verb=${1:?verb}; service=${2:?service}; account=${3:?account}
# A newline or space would end the command `security -i` reads and start another.
bad() { case "$1" in *[![:graph:]]*) return 0 ;; esac; return 1; }
quote() { printf '"%s"' "$(printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')"; }
case "$verb" in
  get) exec security find-generic-password -s "$service" -a "$account" -w ;;
  put)
    value=$(cat)
    if bad "$account" || bad "$service" || bad "$value"; then
      echo "account or value holds a control character or whitespace" >&2; exit 1
    fi
    printf 'add-generic-password -U -s %s -a %s -w %s\n' "$(quote "$service")" "$(quote "$account")" "$(quote "$value")" | security -i ;;
  delete) exec security delete-generic-password -s "$service" -a "$account" ;;
  *) echo "unknown verb: $verb" >&2; exit 2 ;;
esac
