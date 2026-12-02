#!/bin/sh
# Speech-to-text provider for op services (stt/1): audio/wav in, text/plain out.
# Usage: run.sh --model <path> --cli <path>
# Reads OP_INPUT, OP_OUTPUT, OP_PARAMS. Exit 0 ok, 2 bad argument or parameter,
# whisper-cli's own code when it fails (no OP_OUTPUT is left then).
set -u

model=""
cli=""
while [ $# -gt 0 ]; do
	case "$1" in
	--model) [ $# -ge 2 ] || { echo "run.sh: --model needs a path" >&2; exit 2; }; model=$2; shift 2 ;;
	--cli) [ $# -ge 2 ] || { echo "run.sh: --cli needs a path" >&2; exit 2; }; cli=$2; shift 2 ;;
	*) echo "run.sh: unknown argument" >&2; exit 2 ;;
	esac
done
[ -n "$model" ] && [ -n "$cli" ] || { echo "run.sh: --model and --cli are required" >&2; exit 2; }
: "${OP_INPUT:?}" "${OP_OUTPUT:?}" "${OP_PARAMS:?}"

# Params are a JSON object. Only {} and {"language":"<value>"} are accepted;
# the value must be auto or two or three lowercase letters.
params=$(cat "$OP_PARAMS") || exit 2
lang=auto
if ! printf '%s' "$params" | tr -d '\n\r' | grep -Eq '^[[:space:]]*\{[[:space:]]*\}[[:space:]]*$'; then
	lang=$(printf '%s' "$params" | tr -d '\n\r' |
		sed -n 's/^[[:space:]]*{[[:space:]]*"language"[[:space:]]*:[[:space:]]*"\([a-z]*\)"[[:space:]]*}[[:space:]]*$/\1/p')
	case "$lang" in
	auto) ;;
	[a-z][a-z] | [a-z][a-z][a-z]) ;;
	*) echo "run.sh: params must be {} or {\"language\": \"auto\" or 2-3 lowercase letters}" >&2; exit 2 ;;
	esac
fi

mkdir -p "${TMPDIR:-/tmp}" || exit 1
work=$(mktemp -d "${TMPDIR:-/tmp}/whisper.XXXXXX") || exit 1
trap 'rm -rf "$work"' EXIT

rm -f "$OP_OUTPUT"
"$cli" -m "$model" -f "$OP_INPUT" -l "$lang" -nt -otxt -of "$work/result" >/dev/null
rc=$?
if [ $rc -ne 0 ] || [ ! -f "$work/result.txt" ]; then
	rm -f "$OP_OUTPUT"
	[ $rc -ne 0 ] || rc=1
	exit $rc
fi

# One line, trimmed, no timestamps.
tr '\n' ' ' <"$work/result.txt" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//' >"$work/trimmed" || { rm -f "$OP_OUTPUT"; exit 1; }
cp "$work/trimmed" "$OP_OUTPUT" || { rm -f "$OP_OUTPUT"; exit 1; }
