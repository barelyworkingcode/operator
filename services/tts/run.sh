#!/bin/sh
# Text-to-speech provider for op services (tts/1): text/plain in, audio/wav out.
# Usage: run.sh --piper <path> --voice <path>
# Reads OP_INPUT, OP_OUTPUT, OP_PARAMS. Exit 0 ok, 2 bad argument or parameter,
# piper's own code when it fails (no OP_OUTPUT is left then).
set -u

piper=""
voice=""
while [ $# -gt 0 ]; do
	case "$1" in
	--piper) [ $# -ge 2 ] || { echo "run.sh: --piper needs a path" >&2; exit 2; }; piper=$2; shift 2 ;;
	--voice) [ $# -ge 2 ] || { echo "run.sh: --voice needs a path" >&2; exit 2; }; voice=$2; shift 2 ;;
	*) echo "run.sh: unknown argument" >&2; exit 2 ;;
	esac
done
[ -n "$piper" ] && [ -n "$voice" ] || { echo "run.sh: --piper and --voice are required" >&2; exit 2; }
: "${OP_INPUT:?}" "${OP_OUTPUT:?}" "${OP_PARAMS:?}"

params=$(cat "$OP_PARAMS") || exit 2
if ! printf '%s' "$params" | tr -d '\n\r' | grep -Eq '^[[:space:]]*\{[[:space:]]*\}[[:space:]]*$'; then
	echo "run.sh: params must be {}" >&2
	exit 2
fi

mkdir -p "${TMPDIR:-/tmp}" || exit 1
work=$(mktemp -d "${TMPDIR:-/tmp}/tts.XXXXXX") || exit 1
trap 'rm -rf "$work"' EXIT

rm -f "$OP_OUTPUT"
"$piper" --model "$voice" --output_file "$work/out.wav" <"$OP_INPUT" >/dev/null
rc=$?
if [ $rc -ne 0 ] || [ ! -f "$work/out.wav" ]; then
	rm -f "$OP_OUTPUT"
	[ $rc -ne 0 ] || rc=1
	exit $rc
fi

cp "$work/out.wav" "$OP_OUTPUT" || { rm -f "$OP_OUTPUT"; exit 1; }
