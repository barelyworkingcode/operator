#!/usr/bin/env bash
# NOTE: never run end to end as a script; written from commands used by hand.
# Copy a checkout into a running guest and run the full e2e suite there. Usage: run-e2e.sh <workdir> <checkout> [optest args]
set -euo pipefail
W=${1:?workdir}; SRC=${2:?checkout}; shift 2; D=$(cd "$(dirname "$0")" && pwd)
SSH="ssh -i $W/key -p 2222 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR"
"$D/vm-ssh.sh" "$W" true
rsync -a --delete --exclude .git -e "$SSH" "$SRC"/ lab@127.0.0.1:operator/
# Run behind git (the build wants a repo).
"$D/vm-ssh.sh" "$W" "cd operator && { git rev-parse --git-dir >/dev/null 2>&1 || git init -q; } && git add -A >/dev/null && git -c user.name=lab -c user.email=lab@localhost commit -qm snap --allow-empty
  export PATH=\$PATH:/usr/local/go/bin; time go run ./e2e/cmd/optest run --full --place docker $*" 2>&1 | tee "$W/full.log"
