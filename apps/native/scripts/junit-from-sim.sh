#!/usr/bin/env bash
# Emit JUnit XML from a test-ios-sim.sh run: one testcase per PASS/FAIL lane line in its stdout log, plus one per
# XCTest case found in each App/build/ios-sim/*.xcresult (via xcresulttool + jq).
# usage: junit-from-sim.sh <test-ios-sim stdout log> <ios-sim out dir> <junit.xml>
set -uo pipefail
log=${1:?log} out=${2:?out dir} xml=${3:?junit.xml}
esc() { sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' -e 's/"/\&quot;/g'; }
body=$(mktemp); tmp=$(mktemp); trap 'rm -f "$body" "$tmp"' EXIT
tests=0 fails=0 skips=0
add() { # suite name status(pass|fail|skip) message
	local s n m
	s=$(printf %s "$1" | esc); n=$(printf %s "$2" | esc); m=$(printf %s "${4:-}" | esc)
	tests=$((tests + 1))
	case $3 in
	pass) printf '    <testcase classname="%s" name="%s"/>\n' "$s" "$n" >>"$body" ;;
	skip) skips=$((skips + 1)); printf '    <testcase classname="%s" name="%s"><skipped message="%s"/></testcase>\n' "$s" "$n" "$m" >>"$body" ;;
	*) fails=$((fails + 1)); printf '    <testcase classname="%s" name="%s"><failure message="%s"/></testcase>\n' "$s" "$n" "$m" >>"$body" ;;
	esac
}
# Lane results.
if [ -f "$log" ]; then
	grep -E '^(PASS|FAIL|SKIP) ' "$log" >"$tmp" || true
	while read -r st name; do rest=""
		case $st in
		PASS) add lanes "$name" pass ;;
		FAIL) add lanes "${name:-lane}" fail "lane failed ${rest:-}" ;;
		SKIP) add lanes "${name:-lane}" skip "${rest:-skipped}" ;;
		esac
	done <"$tmp"
fi
# Individual UI test cases.
for b in "$out"/*.xcresult; do
	[ -d "$b" ] || continue
	dev=$(basename "$b" .xcresult)
	xcrun xcresulttool get test-results tests --path "$b" 2>/dev/null | jq -r '
		.. | objects | select(.nodeType == "Test Case")
		| [(.nodeIdentifier // .name), (.result // "Failed"),
		   ([.. | objects | select(.nodeType == "Failure Message") | .name] | join("; "))] | @tsv' >"$tmp" || true
	while IFS=$'\t' read -r id res msg; do
		case $res in
		Passed) add "ui.$dev" "$id" pass ;;
		Skipped) add "ui.$dev" "$id" skip "$msg" ;;
		*) add "ui.$dev" "$id" fail "$msg" ;;
		esac
	done <"$tmp"
done
# No lanes and no cases at all means the run never started: report one failure so the publish step is red.
[ "$tests" = 0 ] && add lanes test-ios-sim fail "no test results were produced"
mkdir -p "$(dirname "$xml")"
{
	echo '<?xml version="1.0" encoding="UTF-8"?>'
	printf '<testsuites>\n  <testsuite name="Operator-iOS" tests="%d" failures="%d" skipped="%d">\n' "$tests" "$fails" "$skips"
	cat "$body"
	echo '  </testsuite>'
	echo '</testsuites>'
} >"$xml"
echo "junit: $tests tests, $fails failures, $skips skipped -> $xml"
