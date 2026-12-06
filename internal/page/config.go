package page

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/authz"
)

const (
	configFile  = "page.json"
	DefaultPort = 7181
	RolePage    = "page"
)

type Config struct {
	Port int    `json:"port,omitempty"` // default 7181
	Base string `json:"base,omitempty"` // the URL a device uses; default http://<first listen address>, else http://127.0.0.1:<port>

	Listen []string `json:"listen,omitempty"` // host:port addresses served besides 127.0.0.1:<port>

	TLS            string `json:"tls,omitempty"`              // "" or "tailnet": serve HTTPS on the node's tailnet name
	TLSPort        int    `json:"tls_port,omitempty"`         // loopback HTTPS port; default 8443
	TLSTailnetPort int    `json:"tls_tailnet_port,omitempty"` // tailnet HTTPS port; default 8443
	TLSListen      string `json:"tls_listen,omitempty"`       // "" or "all": also serve HTTPS on 0.0.0.0:<tls_port>

	TailnetSignIn        string   `json:"tailnet_signin,omitempty"`         // "", "require"
	TailnetSignInDevices []string `json:"tailnet_signin_devices,omitempty"` // node names; none empty

	ServicePrefer map[string][]string `json:"service_prefer,omitempty"` // interface -> provider nodes in order; "local" is this node
	ServiceNodes  []string            `json:"service_nodes,omitempty"`  // peers the page may use as service providers
}

const (
	TLSTailnet         = "tailnet"
	TLSListenAll       = "all"
	defaultTLSPort     = 8443
	defaultTailnetPort = 8443
)

var configKeys = []string{"port", "base", "listen", "tls", "tls_port", "tls_tailnet_port", "tls_listen", "tailnet_signin", "tailnet_signin_devices", "service_prefer", "service_nodes"}

var serviceInterfaceRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}/[1-9][0-9]{0,2}$`)

func (c Config) tlsPort() int {
	if c.TLSPort == 0 {
		return defaultTLSPort
	}
	return c.TLSPort
}

func (c Config) tailnetPort() int {
	if c.TLSTailnetPort == 0 {
		return defaultTailnetPort
	}
	return c.TLSTailnetPort
}

func ConfigPath(stateDir string) string { return filepath.Join(stateDir, configFile) }

func (c Config) port() int {
	if c.Port == 0 {
		return DefaultPort
	}
	return c.Port
}

// BaseURL is the URL a device uses, with no trailing slash.
func (c Config) BaseURL() string {
	if c.Base != "" {
		return strings.TrimRight(c.Base, "/")
	}
	if len(c.Listen) > 0 {
		return "http://" + c.Listen[0]
	}
	return "http://127.0.0.1:" + strconv.Itoa(c.port())
}

// TailnetURL is the page's HTTPS address on the node's tailnet name, the one a phone on the tailnet
// reaches; the port is left out when it is 443.
func (c Config) TailnetURL(name string) string {
	return tailnetURL(name, c.tailnetPort())
}

func tailnetURL(name string, port int) string {
	u := "https://" + name
	if port != 443 && port != 0 {
		u += ":" + strconv.Itoa(port)
	}
	return u
}

// ValidListen accepts host:port with a host and with a port from 1 to 65535.
func ValidListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if n, convErr := strconv.Atoi(port); err != nil || host == "" || convErr != nil || n < 1 || n > 65535 {
		return errors.New("not an address: use host:port, such as 0.0.0.0:7181")
	}
	return nil
}

// ValidListenFor is ValidListen plus the rule that an address cannot repeat the page's own loopback
// address: the loopback listener already answers on that port, so the bind would always fail.
func ValidListenFor(addr string, c Config) error {
	if err := ValidListen(addr); err != nil {
		return err
	}
	if repeatsLoopback(addr, c) {
		return fmt.Errorf("repeats the page's own loopback port %d: drop --page-listen, the page already answers there", c.port())
	}
	return nil
}

func repeatsLoopback(addr string, c Config) bool {
	host, port, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(port)
	return n == c.port() && isLoopbackHost(host)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidBase accepts an http or https URL with a host and no path, query or fragment beyond a slash.
func ValidBase(base string) error {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return errors.New("not a base URL: use http://host:port or https://host")
	}
	return nil
}

// LoadConfig reports false when page.json does not exist. An error names the key at fault.
func LoadConfig(stateDir string) (Config, bool, error) {
	var c Config
	path := ConfigPath(stateDir)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, fmt.Errorf("read %s: %w", path, err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return c, false, fmt.Errorf("decode %s: %w", path, err)
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		if !slices.Contains(configKeys, k) {
			return c, false, fmt.Errorf("%s: unknown key %q; the keys are port, base, listen, tls, tls_port, tls_tailnet_port, tls_listen, tailnet_signin, tailnet_signin_devices, service_prefer and service_nodes", path, k)
		}
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, false, fmt.Errorf("%s: a key has the wrong type: %w", path, err)
	}
	if c.Port != 0 && (c.Port < 1 || c.Port > 65535) {
		return c, false, fmt.Errorf("%s: port %d is not between 1 and 65535", path, c.Port)
	}
	if c.TLS != "" && c.TLS != TLSTailnet {
		return c, false, fmt.Errorf(`%s: tls %q is not "tailnet"; use "tailnet" or leave tls out`, path, c.TLS)
	}
	if c.TLSListen != "" && c.TLSListen != TLSListenAll {
		return c, false, fmt.Errorf(`%s: tls_listen %q is not "all"; use "all" or leave tls_listen out`, path, c.TLSListen)
	}
	if c.TLSListen != "" && c.TLS != TLSTailnet {
		return c, false, fmt.Errorf(`%s: tls_listen needs "tls": "tailnet"; the listener uses the tailnet certificate`, path)
	}
	if c.TailnetSignIn == "view" { // the retired view mode loads as off
		c.TailnetSignIn, c.TailnetSignInDevices = "", nil
	}
	if err := c.validateTailnetSignIn(path); err != nil {
		return c, false, err
	}
	for _, k := range []struct {
		key string
		n   int
	}{{"tls_port", c.TLSPort}, {"tls_tailnet_port", c.TLSTailnetPort}} {
		if k.n != 0 && (k.n < 1 || k.n > 65535) {
			return c, false, fmt.Errorf("%s: %s %d is not between 1 and 65535", path, k.key, k.n)
		}
	}
	if c.Base != "" {
		if err := ValidBase(c.Base); err != nil {
			return c, false, fmt.Errorf("%s: base %q is %w", path, c.Base, err)
		}
	}
	for i, a := range c.Listen {
		if err := ValidListen(a); err != nil {
			return c, false, fmt.Errorf("%s: listen[%d] %q %s", path, i, a, errText(err))
		}
	}
	if err := c.validateServices(path); err != nil {
		return c, false, err
	}
	return c, true, nil
}

func (c Config) validateTailnetSignIn(path string) error {
	if c.TailnetSignIn == "" {
		if len(c.TailnetSignInDevices) > 0 {
			return fmt.Errorf(`%s: tailnet_signin_devices needs tailnet_signin set to "require"`, path)
		}
		return nil
	}
	if c.TailnetSignIn != authz.TailnetRequire {
		return fmt.Errorf(`%s: tailnet_signin %q is not "require"; use it or leave tailnet_signin out`, path, c.TailnetSignIn)
	}
	if c.TLS != TLSTailnet {
		return fmt.Errorf(`%s: tailnet_signin needs "tls": "tailnet"; the identity check runs on the tailnet listener only`, path)
	}
	if len(c.TailnetSignInDevices) == 0 || slices.Contains(c.TailnetSignInDevices, "") {
		return fmt.Errorf(`%s: tailnet_signin_devices is a non-empty list of node names such as "phone"; tailnet_signin admits no device without it`, path)
	}
	return nil
}

func (c Config) validateServices(path string) error {
	for iface, nodes := range c.ServicePrefer {
		if !serviceInterfaceRe.MatchString(iface) {
			return fmt.Errorf("%s: service_prefer key %q is not an interface such as stt/1", path, iface)
		}
		if len(nodes) == 0 || slices.Contains(nodes, "") {
			return fmt.Errorf("%s: service_prefer[%q] is a non-empty list of node names", path, iface)
		}
	}
	if slices.Contains(c.ServiceNodes, "") {
		return fmt.Errorf("%s: service_nodes holds an empty node name; list node names such as \"gpubox\"", path)
	}
	return nil
}

// errText reads "is not an address…" and "repeats the port…" after a subject.
func errText(err error) string {
	if strings.HasPrefix(err.Error(), "not an address") {
		return "is " + err.Error()
	}
	return err.Error()
}

func SaveConfig(stateDir string, c Config) error {
	return atomicfile.WriteJSON(ConfigPath(stateDir), c, 0o600)
}

// OwnStateDir reports whether stateDir is <home>/.op for the home the user database gives the current user.
// user.Current is avoided on Unix: without cgo it falls back to $HOME, so every scratch HOME would pass.
func OwnStateDir(stateDir string) bool {
	var u *user.User
	var err error
	if runtime.GOOS == "windows" {
		u, err = user.Current()
	} else {
		u, err = user.LookupId(strconv.Itoa(os.Getuid()))
	}
	if err != nil || u.HomeDir == "" {
		return false
	}
	return resolveDir(filepath.Dir(stateDir)) == resolveDir(u.HomeDir) && filepath.Base(stateDir) == ".op"
}

func resolveDir(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return filepath.Clean(dir)
}

// EnsurePort makes page.json name a port outside the user's own ~/.op, where the page keeps 7181.
func EnsurePort(stateDir string) (Config, error) {
	c, ok, err := LoadConfig(stateDir)
	if err != nil {
		return c, err
	}
	if ok && c.Port != 0 {
		return c, nil
	}
	if OwnStateDir(stateDir) {
		if !ok {
			c.Port = DefaultPort
			return c, saveWrapped(stateDir, c)
		}
		return c, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return c, fmt.Errorf("pick a free page port: %w", err)
	}
	c.Port = ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return c, saveWrapped(stateDir, c)
}

func saveWrapped(stateDir string, c Config) error {
	if err := SaveConfig(stateDir, c); err != nil {
		return fmt.Errorf("save the page config: %w", err)
	}
	return nil
}
