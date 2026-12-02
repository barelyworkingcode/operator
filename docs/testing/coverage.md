# Backend coverage

## Method
- `optest run --full --cover` (and `optest build --cover`) builds `op` and `op-next` with `go build -cover -coverpkg=./...`. The stand-in, the fixture
  and the test binaries are built plain, so only the real `op` is measured.
- `--cover` is refused with `--in-place` and with `--kvm`.
- The runner sets `GOCOVERDIR=/cover` in the environment of every command it runs in the box, so every `op` process (CLI calls, node daemons, sessions,
  the upgraded build) writes there. Before the box goes down the runner stops each node with its credential (a daemon writes its counters only on a
  normal exit), then copies `/cover` to `./cover-<run>/` on the host (git-ignored).
- A process killed by SIGKILL, or one that crashes, writes nothing. Tests that kill a node on purpose lose that process's counters, so the numbers are a floor.
- Only linux code is built and run, so `*_windows.go` and `*_darwin.go` files are absent from the profile (not counted as uncovered).

## Command
```
go run ./e2e/cmd/optest run --full --cover
go tool covdata merge -i=cover-<run> -o=<merged dir>
go tool covdata textfmt -i=<merged dir> -o cover.txt
go tool cover -func=cover.txt                            # "total:" is the overall line
```
