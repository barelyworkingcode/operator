#!/bin/sh
# Example OP_CREDSTORE_CMD program for the Linux secret service (libsecret).
# Called as: secret-tool.sh get|put|delete <service> <account>. The value arrives on stdin (put) and leaves on stdout (get).
set -eu
verb=${1:?verb}; service=${2:?service}; account=${3:?account}
case "$verb" in
  get) exec secret-tool lookup service "$service" account "$account" ;;
  put) exec secret-tool store --label="$service" service "$service" account "$account" ;;
  delete) exec secret-tool clear service "$service" account "$account" ;;
  *) echo "unknown verb: $verb" >&2; exit 2 ;;
esac
