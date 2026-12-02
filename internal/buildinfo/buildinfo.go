package buildinfo

import (
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"time"
)

var (
	Version = "dev"
	Commit  = "unknown"
	Built   = "unknown"
	// Stamp is "opstamp[<version>]", linked in by scripts/build.sh; install reads it back from
	// another build's bytes. Linked in as a variable the linker must see read, see install.stampKept.
	Stamp = ""
)

type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Built   string `json:"built"`
}

func Current() Info {
	return Info{Version: Version, Commit: Commit, OS: runtime.GOOS, Arch: runtime.GOARCH, Built: Built}
}

func (i Info) WriteText(w io.Writer) error {
	_, err := fmt.Fprintf(w, "op %s %s %s/%s built %s\n", i.Version, i.Commit, i.OS, i.Arch, i.builtMinute())
	return err
}

// builtMinute is Built to the minute in UTC; a value that is not RFC 3339 prints as given.
func (i Info) builtMinute() string {
	t, err := time.Parse(time.RFC3339, i.Built)
	if err != nil {
		return i.Built
	}
	return t.UTC().Format("2006-01-02T15:04Z")
}

func (i Info) WriteJSON(w io.Writer) error {
	return json.NewEncoder(w).Encode(i)
}
