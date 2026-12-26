#!/usr/bin/env bash
# The native app's tests on a Mac with Xcode, headless: the Swift package's unit tests, then the iOS UI tests
# (OperatorUITests-iOS) on each device type below, with their screenshots exported to App/build/ios-sim/<device>/.
# Each run creates its own simulators, "op-<device>-<pid>" on the newest iOS runtime, and deletes them on exit, so runs
# from separate checkouts can overlap. The name keeps the device type because the UI tests look for "Duo" in it.
# Needs xcodegen, jq and App/Frameworks/OperatorTSNet.xcframework (scripts/build-tsnet.sh --apple).
# The UI tests are built once (build-ios, into App/build/ios-derived, kept between runs), then run on every simulator
# at the same time, each logging to App/build/ios-sim/<device>.log.
# --device <type> runs the UI tests on that device type only; --only <TestClass[/testMethod]> runs only that UI test and
# skips the package tests. A red UI run prints a "failure <device>: <test>: <message>" line per failed assertion.
# --e2e then runs LiveE2EUITests on each simulator in turn against its own fresh scratch node (devnode.sh up --e2e).
# First prints each simulator's iOS runtime and build and the iphonesimulator SDK version, and stops with
# "FAIL sim-os" when a runtime's major.minor is older than the SDK's or the SDK version, runtime version or runtime build cannot be read.
# Turns off each simulator's system sound daemon, which plays through the host's speakers.
# Stops with "FAIL sim-prefs" when another account owns the simulator preferences object; SIM_PREFS_WAIT=<minutes> (CI)
# waits that long first. Removes the object at the end when this account owns it and has no simulator booted.
# Stops with "FAIL cap" and exit 1 after 20 minutes, not counting the SIM_PREFS_WAIT wait.
# Prints PASS, FAIL or SKIP per step; exits 0 when every step that ran passed and a simulator ran, 1 otherwise, 2 on a
# usage error.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
out="$root/App/build/ios-sim"
derived="$root/App/build/ios-derived"
devices=("iPhone 18 Pro" "iPhone Duo")
only=()
e2e=0
usage() { echo "usage: test-ios-sim.sh [--only <TestClass[/testMethod]>] [--device <type>] [--e2e]" >&2; exit 2; }
while [ $# -gt 0 ]; do
	case $1 in
	--only) [ $# -ge 2 ] || usage; only=("-only-testing:OperatorUITests-iOS/$2"); shift 2 ;;
	--device) [ $# -ge 2 ] || usage; devices=("$2"); shift 2 ;;
	--e2e) e2e=1; shift ;;
	*) usage ;;
	esac
done
failed=0

rm -rf "$out"
mkdir -p "$out"

step() { # name, command...
	now=$1
	shift
	if "$@"; then echo "PASS $now"; else echo "FAIL $now"; failed=1; fi
}

# IntegrationTests need a dev node (scripts/integration.sh) and skip themselves without one, so they are left out
# here; a run where every remaining test skipped or none ran fails.
swift_tests() {
	local log="$out/swift-test.log"
	swift test --package-path "$root" --skip IntegrationTests 2>&1 | tee "$log" || return 1
	ran_tests "$log"
}

# Each XCTest suite ends with "Executed N tests, with S tests skipped and F failures"; an empty bundle says
# "Executed 0 tests". Passes when the suites ran a test that did not skip and none failed.
ran_tests() { # log
	awk '/Executed [0-9]+ tests?/ {
		n = $0; sub(/.*Executed /, "", n); n += 0
		s = 0; if (match($0, /with [0-9]+ tests? skipped/)) { s = substr($0, RSTART + 5) + 0 }
		f = 0; if (match($0, /[0-9]+ failures?/)) { f = substr($0, RSTART) + 0 }
		run += n - s; failed += f
	} END {
		if (failed > 0) { print "unit test failures: " failed > "/dev/stderr"; exit 1 }
		if (run <= 0) { print "no unit test ran" > "/dev/stderr"; exit 1 }
	}' "$1"
}

failures() { # device, result bundle
	xcrun xcresulttool get test-results tests --path "$2" | jq -r --arg d "$1" \
		'.. | objects | select(.nodeType == "Test Case") | .nodeIdentifier as $t | .. | objects | select(.nodeType == "Failure Message") | "failure \($d): \($t): \(.name)"'
}

# SwiftTerm's build plugin needs -skipPackagePluginValidation in a headless xcodebuild.
xcb() { # action, args...
	xcodebuild "$1" -quiet -skipPackagePluginValidation \
		-project "$root/App/Operator.xcodeproj" -scheme Operator-iOS -derivedDataPath "$derived" \
		"${@:2}" CODE_SIGNING_ALLOWED=NO
}

ios_run() { # device, udid
	local udid=$2 sound=com.apple.audio.systemsoundserver-simd
	xcrun simctl boot "$udid"
	# disable keeps the daemon from starting again; bootout stops the one already loaded.
	xcrun simctl spawn "$udid" launchctl disable "system/$sound" >/dev/null 2>&1
	xcrun simctl spawn "$udid" launchctl bootout "system/$sound" >/dev/null 2>&1
	xcb test-without-building -destination "platform=iOS Simulator,id=$udid" \
		-resultBundlePath "$out/$1.xcresult" ${only[@]+"${only[@]}"} >"$out/$1.log" 2>&1
}

ios_result() { # device, xcodebuild status
	local d=$1 rc=$2
	if [ "$rc" != 0 ] && [ -d "$out/$d.xcresult" ]; then
		failures "$d" "$out/$d.xcresult"
	fi
	if [ -d "$out/$d.xcresult" ]; then
		mkdir -p "$out/$d"
		xcrun xcresulttool export attachments --path "$out/$d.xcresult" --output-path "$out/$d" >/dev/null || rc=1
	fi
	return "$rc"
}

e2e_tests() { # device, udid
	local d=$1 rc
	export OP_DEVNODE_DIR
	OP_DEVNODE_DIR=$(mktemp -d /tmp/op-ios-e2e.XXXXXX)
	"$here/devnode.sh" up --e2e >/dev/null || { "$here/devnode.sh" down; return 1; }
	TEST_RUNNER_OP_E2E_LINK="$("$here/devnode.sh" link)" \
		xcb test-without-building -destination "platform=iOS Simulator,id=$2" \
		-only-testing:OperatorUITests-iOS/LiveE2EUITests -resultBundlePath "$out/e2e-$d.xcresult"
	rc=$?
	[ $rc != 0 ] && [ -d "$out/e2e-$d.xcresult" ] && failures "e2e:$d" "$out/e2e-$d.xcresult"
	"$here/devnode.sh" down
	return $rc
}

# True when major.minor of $1 is below that of $2, compared as numbers.
older_than() { # version, version
	local a1 a2 b1 b2
	IFS=. read -r a1 a2 _ <<<"$1"
	IFS=. read -r b1 b2 _ <<<"$2"
	[ "${a1:-0}" -lt "${b1:-0}" ] || { [ "${a1:-0}" -eq "${b1:-0}" ] && [ "${a2:-0}" -lt "${b2:-0}" ]; }
}

# The iOS 27.3 simulator keeps its preference change counters in one shared-memory object for the whole Mac. The first
# account to boot a simulator owns it; in every other account each preference read then goes to a daemon, and UI steps
# run many times slower. SIM_PREFS_OBJECT names another object, for testing this function.
sim_prefs_object=${SIM_PREFS_OBJECT:-apple.sim.cfprefs.user.daemonv}
sim_prefs_end=$((SECONDS + ${SIM_PREFS_WAIT:-0} * 60))
sim_prefs_py() { # owner (prints another account that owns the object) | release
	/usr/bin/python3 -I - "$1" "$sim_prefs_object" 2>/dev/null <<'PY'
import ctypes, os, pwd, subprocess, sys, time
verb, name, me = sys.argv[1], sys.argv[2].encode(), os.getuid()
libc = ctypes.CDLL(None)
fd = libc.shm_open(name, os.O_RDONLY)
if fd < 0:
    sys.exit()
owner = os.fstat(fd).st_uid
if verb == "owner" and owner != me:
    try: print(pwd.getpwuid(owner).pw_name)
    except KeyError: print(owner)
if verb == "release" and owner == me:
    for _ in range(20):  # a deleted simulator takes a moment to end
        if subprocess.run(["/usr/bin/pgrep", "-u", str(me), "-x", "launchd_sim"], stdout=subprocess.DEVNULL).returncode == 1:
            libc.shm_unlink(name)
            break
        time.sleep(0.5)
PY
}
sim_prefs() { # check | release
	local owner left
	if [ "$1" = release ]; then sim_prefs_py release || true; return 0; fi
	while owner=$(sim_prefs_py owner) || true; [ -n "$owner" ]; do
		left=$((sim_prefs_end - SECONDS))
		if [ "$left" -le 0 ]; then
			echo "FAIL sim-prefs: account $owner owns the simulator preferences object, so UI tests in this account would run many times slower. Wait for the simulator run in $owner to end, or as $owner run: xcrun simctl shutdown all && xcrun simctl --set testing shutdown all && /usr/bin/python3 -c 'import ctypes, os; c = ctypes.CDLL(None, use_errno=True); print(\"removed\" if c.shm_unlink(b\"$sim_prefs_object\") == 0 else \"not removed: \" + os.strerror(ctypes.get_errno()))'"
			return 1
		fi
		echo "sim-prefs: waiting for account $owner to finish with the simulators, $(((left + 59) / 60)) min left"
		sleep $((left < 60 ? left : 60))
	done
}

# An interrupted run leaves xcodebuild going, directly below this shell or below an ios_run subshell.
kill_children() {
	local p
	for p in $(pgrep -P $$) $$; do pkill -P "$p"; done
}

cap_left=1200 now=sim-create
# bash runs the USR1 trap only once a foreground command has ended, so the timer also stops the children.
cap_start() {
	cap_from=$SECONDS
	(sleep "$cap_left" && kill -USR1 $$ && kill_children) >/dev/null 2>&1 &
	cap_pid=$!
	disown "$cap_pid" # no "Terminated" line when it is stopped
}
trap 'echo "FAIL cap: over the 20 minute limit in step $now"; exit 1' USR1

udids=()
clean_up() {
	local u
	kill_children
	for u in ${udids[@]+"${udids[@]}"}; do xcrun simctl delete "$u"; done
	sim_prefs release
}
trap clean_up EXIT

sim_prefs check || exit 1
cap_start

types=$(xcrun simctl list devicetypes | sed -n 's/ (com\.apple\..*//p')
installed=()
for d in "${devices[@]}"; do
	if ! grep -qxF -e "$d" <<<"$types"; then echo "SKIP ios:$d not installed"; continue; fi
	udid=$(xcrun simctl create "op-$d-$$" "$d") || { echo "FAIL sim-create: cannot create a $d simulator"; exit 1; }
	installed+=("$d")
	udids+=("$udid")
done

is_ver() { case $1 in '' | *[!0-9.]* | .* | *. | *..*) return 1 ;; esac; }

# A simulator whose iOS runtime is older than the SDK xcodebuild builds against cannot run the build.
sdk=$(xcrun --sdk iphonesimulator --show-sdk-version) || sdk=
sims=$(xcrun simctl list -j) || sims=
if ! is_ver "$sdk"; then
	echo "FAIL sim-os: cannot read the iphonesimulator SDK version (xcrun --sdk iphonesimulator --show-sdk-version); install Xcode or select it with xcode-select -s"
	exit 1
fi
for d in ${installed[@]+"${installed[@]}"}; do
	ver= build=
	read -r ver build < <(jq -r --arg d "op-$d-$$" '[.devices | to_entries[] | select(any(.value[]; .name == $d and .isAvailable)) | .key] as $ids
		| [.runtimes[] | select((.identifier | startswith("com.apple.CoreSimulator.SimRuntime.iOS-")) and (.identifier as $i | $ids | index($i)))]
		| max_by(.version | split(".") | map(tonumber)) | select(. != null) | "\(.version) \(.buildversion)"' <<<"$sims" 2>/dev/null)
	if ! is_ver "$ver" || [ -z "$build" ] || [ "$build" = null ]; then
		echo "FAIL sim-os: cannot read the iOS runtime of $d from xcrun simctl list -j; install the iOS $sdk simulator runtime (xcodebuild -downloadPlatform iOS)"
		exit 1
	fi
	echo "sim $d: iOS $ver ($build), iphonesimulator SDK $sdk"
	if older_than "$ver" "$sdk"; then
		echo "FAIL sim-os: $d runs iOS $ver but Xcode builds for iOS $sdk; install the iOS $sdk simulator runtime (xcodebuild -downloadPlatform iOS) or use the Xcode that matches iOS $ver"
		exit 1
	fi
done

if [ ${#only[@]} = 0 ]; then step swift swift_tests; else echo "SKIP swift --only"; fi
step xcodegen bash -c 'cd "$1/App" && xcodegen' _ "$root"

if [ ${#installed[@]} = 0 ]; then
	echo "FAIL ios: none of ${devices[*]} is installed" >&2
	failed=1
# A single simulator builds only the host's architecture, as xcodebuild test did; every simulator runs that build.
elif now=build-ios; xcb build-for-testing -destination "platform=iOS Simulator,id=${udids[0]}"; then
	echo "PASS build-ios"
	pkill -P "$cap_pid" # the wait below is not counted
	cap_left=$((cap_left - SECONDS + cap_from))
	sim_prefs check || exit 1 # again: the build takes minutes
	cap_start
	pids=() rcs=() now="ios:${installed[*]}"
	for i in "${!installed[@]}"; do
		ios_run "${installed[$i]}" "${udids[$i]}" &
		pids+=($!)
	done
	for i in "${!installed[@]}"; do
		wait "${pids[$i]}"
		rcs+=($?)
	done
	for i in "${!installed[@]}"; do
		step "ios:${installed[$i]}" ios_result "${installed[$i]}" "${rcs[$i]}"
	done
	if [ "$e2e" = 1 ]; then
		for i in "${!installed[@]}"; do step "e2e:${installed[$i]}" e2e_tests "${installed[$i]}" "${udids[$i]}"; done
	fi
else
	echo "FAIL build-ios"
	failed=1
fi

echo "screenshots: $out/<device>/ (manifest.json names them)"
exit "$failed"
