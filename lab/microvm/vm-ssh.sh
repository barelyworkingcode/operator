#!/usr/bin/env bash
# Run a command in the guest, retrying until ssh answers (up to 3 minutes).
W=${1:?workdir}; shift
for i in $(seq 90); do
  ssh -i "$W/key" -p 2222 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=3 lab@127.0.0.1 "$@" && exit 0
  [ $? -eq 255 ] || exit $?
  sleep 2
done
echo "vm-ssh: guest not reachable" >&2; exit 1
