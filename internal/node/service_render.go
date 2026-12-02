package node

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
)

// The service file text and paths are shared and carry no build tag, so each OS's boot code
// and the golden test can use them. Only the tool calls (launchctl, systemctl) stay in the per-OS files.

const launchLabel = "op.node"

type unitFiles struct{ user, dir, unit, wants, link string }

func unitPaths() (unitFiles, error) {
	u, err := user.Current()
	if err != nil {
		return unitFiles{}, bootFailed("run: scripts/node-setup.sh --no-join", "find the current user: %v", err)
	}
	dir, _, err := ServiceSeams()
	if err != nil {
		return unitFiles{}, bootFailed("set both or neither", "%v", err)
	}
	if dir == "" {
		if u.HomeDir == "" {
			return unitFiles{}, bootFailed("run: scripts/node-setup.sh --no-join", "the current user has no home folder")
		}
		dir = filepath.Join(u.HomeDir, ".config", "systemd", "user")
	}
	f := unitFiles{user: u.Username, dir: dir, unit: filepath.Join(dir, bootName+".service")}
	f.wants = filepath.Join(dir, "default.target.wants")
	f.link = filepath.Join(f.wants, bootName+".service")
	return f, nil
}

func plistPath() (string, error) {
	dir, _, err := ServiceSeams()
	if err != nil {
		return "", bootFailed("set both or neither", "%v", err)
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", bootFailed("run: scripts/node-setup.sh --no-join", "find the home folder: %v", err)
		}
		dir = filepath.Join(home, "Library", "LaunchAgents")
	}
	return filepath.Join(dir, launchLabel+".plist"), nil
}

func plistText(e BootEntry) []byte {
	var b bytes.Buffer
	str := func(s string) string {
		var esc bytes.Buffer
		_ = xml.EscapeText(&esc, []byte(s))
		return esc.String()
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>op.node</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, a := range []string{e.Self, "node", "up", "--foreground", "--service"} {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", str(a))
	}
	b.WriteString("\t</array>\n")
	fmt.Fprintf(&b, "\t<key>WorkingDirectory</key>\n\t<string>%s</string>\n", str(e.StateDir))
	fmt.Fprintf(&b, "\t<key>StandardErrorPath</key>\n\t<string>%s</string>\n", str(filepath.Join(dirPath(e.StateDir), errLogFile)))
	if e.Path != "" {
		fmt.Fprintf(&b, "\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>PATH</key>\n\t\t<string>%s</string>\n\t</dict>\n", str(e.Path))
	}
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n</dict>\n</plist>\n")
	return b.Bytes()
}

// plistWorkingDir returns the WorkingDirectory the service file names.
func plistWorkingDir(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	dec := xml.NewDecoder(f)
	var elem, text string
	afterKey := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			elem, text = t.Name.Local, ""
		case xml.CharData:
			text += string(t)
		case xml.EndElement:
			switch {
			case t.Name.Local == "key":
				afterKey = elem == "key" && text == "WorkingDirectory"
			case t.Name.Local == "string" && afterKey:
				return text, true
			default:
				afterKey = false
			}
		}
	}
}
