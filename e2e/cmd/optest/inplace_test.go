package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func buildTool(t *testing.T, pkg string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "tool")
	if out, err := exec.Command("go", "build", "-o", bin, pkg).CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, out)
	}
	return bin
}

// TestInPlaceRun is Linux-only, and only in an op container: it needs the container's own op node for the canary.
func TestInPlaceRun(t *testing.T) {
	if os.Getenv("OP_CONTAINER") != "1" {
		t.Skip("in-place runs need an op container (OP_CONTAINER=1 is not set)")
	}
	bin := buildTool(t, ".")
	c := exec.Command(bin, "run", "--in-place", "--pkg", "./e2e/verbs/host,./e2e/verbs/meta", "--run", "^(TestContainerShellOK|TestContainerAddOK|TestContainerUpOK|TestVersionOK)$")
	c.Dir = "../../.."
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	text := out.String()
	if err != nil {
		t.Fatalf("optest run --in-place: %v\n%s", err, text)
	}
	m := regexp.MustCompile(`optest: pass (\d+) fail (\d+) `).FindStringSubmatch(text)
	if m == nil || m[1] != "4" || m[2] != "0" {
		t.Fatalf("summary line: want pass 4 and fail 0, got %v\n%s", m, text)
	}
	if l := regexp.MustCompile(`left out [^\n]*`).FindString(text); l != "" {
		t.Fatalf("a test file was left out: %s", l)
	}
	if !strings.Contains(text, "optest: cli 2 packages, lanes 2,") {
		t.Fatalf("want 2 packages on 2 lanes:\n%s", text)
	}
	if !strings.Contains(text, "canary: own node unchanged") {
		t.Fatalf("no canary line in the output:\n%s", text)
	}
	f := regexp.MustCompile(`in place: (\S+)`).FindStringSubmatch(text)
	if f == nil {
		t.Fatalf("no run folder line in the output:\n%s", text)
	}
	folder := f[1]
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Fatalf("run folder %s still exists after the run: %v", folder, err)
	}
	environs, _ := filepath.Glob("/proc/[0-9]*/environ")
	for _, path := range environs {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if bytes.Contains(b, []byte("HOME="+folder)) {
			t.Fatalf("a process is left with HOME under %s: %s", folder, path)
		}
	}
}

// TestInPlaceRefusals is cross-platform: every row refuses before any node starts.
func TestInPlaceRefusals(t *testing.T) {
	fixture := buildTool(t, "../fixture")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OPTEST_TMP", "")
	cases := []struct {
		name      string
		container string
		tmp       string
		args      []string
		mention   string
	}{
		{"outside a container", "", "", []string{"--pkg", "./e2e/verbs/meta"}, "OP_CONTAINER"},
		{"in-place kvm outside a container", "", "", []string{"--kvm", "--pkg", "./e2e/verbs/host"}, "OP_CONTAINER"},
		{"net tailscale without dev bindings", "1", "", []string{"--net", "tailscale", "--pkg", "./e2e/verbs/meta"}, "explicit TS_DEV_TAILNET"},
		{"place", "1", "", []string{"--place", "docker", "--pkg", "./e2e/verbs/meta"}, "place"},
		{"keep", "1", "", []string{"--keep", "--pkg", "./e2e/verbs/meta"}, "keep"},
		{"cover", "1", "", []string{"--cover", "--pkg", "./e2e/verbs/meta"}, "cover"},
		{"run folder in own state", "1", filepath.Join(home, ".op", "x"), []string{"--pkg", "./e2e/verbs/meta"}, filepath.Join(home, ".op", "x")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OP_CONTAINER", tc.container)
			t.Setenv("OPTEST_TMP", tc.tmp)
			// Fake credentials and no tailnet id: only the TS_DEV_TAILNET check can refuse the net tailscale row.
			t.Setenv("TS_DEV_KEY", "fake-key")
			t.Setenv("TS_DEV_CLIENT_ID", "fake-client")
			t.Setenv("TS_DEV_TAILNET", "")
			code, err := cmdRun(append([]string{"--in-place"}, tc.args...))
			if code != 2 || err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("want exit 2 naming %q, got code %d err %v", tc.mention, code, err)
			}
		})
	}
	t.Run("fixture up without the marker", func(t *testing.T) {
		c := exec.Command(fixture, "up", "--nodes", "3", "--net", "loop", "--run", "refusal")
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "OPTEST_ROOT=" + t.TempDir()}
		out, err := c.CombinedOutput()
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != 2 || !strings.Contains(string(out), "OP_TEST_INPLACE") {
			t.Fatalf("want exit 2 naming OP_TEST_INPLACE, got %v\n%s", err, out)
		}
	})
}

func TestInPlaceBrowserMissing(t *testing.T) {
	if _, err := os.Stat(pwCLI); err != nil {
		t.Skip(pwCLI + " is not here")
	}
	t.Setenv("OP_CONTAINER", "1")
	t.Setenv("OPTEST_TMP", "")
	empty := t.TempDir()
	t.Setenv("PLAYWRIGHT_BROWSERS_PATH", empty)
	webkit := "PLAYWRIGHT_BROWSERS_PATH=" + empty + " node " + pwCLI + " install webkit"
	chromium := "PLAYWRIGHT_BROWSERS_PATH=" + empty + " node " + pwCLI + " install chromium"
	cases := []struct{ name, pkg, want string }{
		{"webkit", "./e2e/page/frontend", webkit},
		{"passkey package with no browsers asks for webkit first", "./e2e/page/serial/passkey", webkit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, err := cmdRun([]string{"--in-place", "--pkg", tc.pkg})
			if code != 2 || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want exit 2 naming %q, got code %d err %v", tc.want, code, err)
			}
		})
	}
	if err := os.Mkdir(filepath.Join(empty, "webkit-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, err := cmdRun([]string{"--in-place", "--pkg", "./e2e/page/serial/passkey"})
	if code != 2 || err == nil || !strings.Contains(err.Error(), chromium) {
		t.Fatalf("want exit 2 naming %q, got code %d err %v", chromium, code, err)
	}
}

func TestPwCore(t *testing.T) {
	t.Parallel()
	touch := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	flat, npm, none := t.TempDir(), t.TempDir(), t.TempDir()
	touch(filepath.Join(flat, "index.js"))
	touch(filepath.Join(npm, "node_modules", "playwright-core", "index.js"))
	for _, c := range []struct{ root, want string }{
		{flat, flat},
		{npm, filepath.Join(npm, "node_modules", "playwright-core")},
		{none, none},
	} {
		if got := pwCore(c.root); got != c.want {
			t.Errorf("pwCore(%s) = %s, want %s", c.root, got, c.want)
		}
	}
}

func TestBrowserThreadEnv(t *testing.T) {
	t.Parallel()
	want := map[string]bool{"WEBKIT_SKIA_CPU_PAINTING_THREADS=1": false, "JSC_numberOfGCMarkers=1": false}
	for _, kv := range browserThreadEnv {
		if _, ok := want[kv]; ok {
			want[kv] = true
		}
	}
	for kv, found := range want {
		if !found {
			t.Errorf("browserThreadEnv lacks %s", kv)
		}
	}
}

func TestPwVersionWarning(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		version string
		warns   bool
	}{{playwrightWant, false}, {"1.65.1", true}, {"", false}} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"version":"`+c.version+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := pwVersionWarning(dir); (got != "") != c.warns {
			t.Errorf("version %q: warning %q, want warning %v", c.version, got, c.warns)
		}
	}
	if got := pwVersionWarning(t.TempDir()); got != "" {
		t.Errorf("no package.json: warning %q, want none", got)
	}
}
