package template

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	opbuild "barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/software"
	"barelyworkingcode/operator/internal/transport"
)

func HostArch() string { return runtime.GOARCH }

// entryPath is the entrypoint that drops root to dev. An engine that ignores the image's USER (krun)
// starts the node as root; where USER is honoured the script just runs the command.
const entryPath = "/usr/local/bin/op-entry"

const entryScript = `#!/bin/sh\nif [ "$(id -u)" = 0 ]; then HOME=/home/dev exec setpriv --reuid=1000 --regid=1000 --init-groups "$@"; fi\nexec "$@"\n`

const (
	tarballTmp = "/tmp/op-dl"
	scriptTmp  = "/tmp/op-install"
)

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func aptInstall(pkgs []string) string {
	return "DEBIAN_FRONTEND=noninteractive apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends " +
		strings.Join(pkgs, " ") + " && rm -rf /var/lib/apt/lists/*"
}

func fetchPkgs(r software.Recipe) []string {
	return append([]string{"curl", "ca-certificates"}, r.Requires...)
}

func expandURL(r software.Recipe, arch string) (string, error) {
	url := strings.ReplaceAll(r.URL, "{version}", r.Version)
	if strings.Contains(r.URL, "{arch}") {
		mapped, ok := r.Arch[arch]
		if !ok {
			return "", fmt.Errorf("recipe has no arch entry for %q", arch)
		}
		url = strings.ReplaceAll(url, "{arch}", mapped)
	}
	return url, nil
}

func pathExport(r software.Recipe) string {
	if len(r.Path) == 0 {
		return ""
	}
	return `export PATH="` + strings.Join(r.Path, ":") + `:$PATH" && `
}

func pathEnv(r software.Recipe) string {
	if len(r.Path) == 0 {
		return ""
	}
	return "ENV PATH=" + strings.Join(r.Path, ":") + ":$PATH\n"
}

// A script step cannot share one RUN with its apt-get: the installer runs as
// dev, and the image has no sudo.
func step(b *strings.Builder, res software.Resolved, arch, refresh string) error {
	r := res.Recipe
	check := "( " + r.Check + " )"
	fmt.Fprintf(b, "# %s (%s)\n", res.Name, res.Source)
	switch r.Kind {
	case software.KindApt:
		fmt.Fprintf(b, "RUN %s && %s\n", aptInstall(r.Packages), check)
	case software.KindTarball:
		url, err := expandURL(r, arch)
		if err != nil {
			return err
		}
		// tar reads a file, not a pipe: GNU tar refuses compressed stdin without -z or -J.
		fmt.Fprintf(b, "RUN %s && mkdir -p %s && curl -fsSLo %s %s && tar -xf %s --strip-components=%d -C %s && rm -f %s && %s%s\n",
			aptInstall(append(fetchPkgs(r), r.Packages...)), quote(r.Dir), tarballTmp, quote(url), tarballTmp, r.Strip, quote(r.Dir), tarballTmp, pathExport(r), check)
		b.WriteString(pathEnv(r))
		if len(r.Path) > 0 {
			fmt.Fprintf(b, "RUN printf '%%s\\n' %s > %s\n",
				quote(`export PATH="`+strings.Join(r.Path, ":")+`:$PATH"`), quote("/etc/profile.d/op-"+res.Name+".sh"))
		}
	case software.KindScript:
		url, err := expandURL(r, arch)
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "RUN %s\n", aptInstall(append(fetchPkgs(r), r.Packages...)))
		bust := ""
		if refresh != "" && software.Floating(res) {
			bust = ": " + quote(refresh) + " && "
		}
		// The installer is a file, not a pipe: dash has no pipefail, so a failed download would pass.
		fmt.Fprintf(b, "USER dev\nRUN %scurl -fsSLo %s %s && %s %s && rm -f %s && %s%s\nUSER root\n",
			bust, scriptTmp, quote(url), r.ShellOrDefault(), scriptTmp, scriptTmp, pathExport(r), check)
		b.WriteString(pathEnv(r))
	case software.KindCommand:
		// Runs as root so it can write a shared folder (Dir), then makes that folder readable by dev.
		keys := make([]string, 0, len(r.Env))
		for k := range r.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(b, "ENV %s=%s\n", k, r.Env[k])
		}
		chmod := ""
		if r.Dir != "" {
			chmod = " && chmod -R a+rX " + quote(r.Dir)
		}
		fmt.Fprintf(b, "RUN %s%s && %s%s\n", r.Run, chmod, pathExport(r), check)
	}
	return nil
}

func Containerfile(stateDir string, t Template, arch string) (string, error) {
	resolved, err := Resolve(stateDir, t)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n", t.From)
	// The node volume mounts at ~/.op/node/tailnet; the runtime makes missing parents of a mount root-owned and
	// the node starts before op container up can chown them, so the image makes them dev's.
	fmt.Fprintf(&b, "RUN useradd -m -u 1000 -s /bin/bash dev && mkdir -p %s && chown dev:dev %s && install -d -o dev -g dev -m 0700 /home/dev/.op /home/dev/.op/node /home/dev/.op/node/tailnet /home/dev/.cache\n", quote(t.Work), quote(t.Work))
	b.WriteString("RUN install -d -o dev -g dev -m 0700 /home/dev/.op/sessions /home/dev/.claude /home/dev/.claude/projects /home/dev/.codex /home/dev/.codex/sessions\n")
	for _, res := range resolved {
		if err := step(&b, res, arch, t.Refresh); err != nil {
			return "", recipeFileError(stateDir, t, res, err)
		}
	}
	fmt.Fprintf(&b, "RUN printf '%%b' %s > %s && chmod 755 %s\n", quote(entryScript), entryPath, entryPath)
	// The op build is part of the image, so its digest is part of the Containerfile and of Revision. The running
	// op's version is too: a new op moves the tag, so a cached image never skips the beside-build version check.
	fmt.Fprintf(&b, "# op-sha256: %s\n# running op: %s\n", opDigest(arch), opbuild.Version)
	b.WriteString("COPY " + opFile + " /usr/local/bin/op\nUSER dev\n")
	// This node runs sessions inside the container it was given.
	b.WriteString("ENV OP_CONTAINER=1\n")
	fmt.Fprintf(&b, "ENTRYPOINT [%q]\n", entryPath)
	fmt.Fprintf(&b, "WORKDIR %s\n", t.Work)
	b.WriteString("CMD [\"/usr/local/bin/op\", \"node\", \"up\", \"--foreground\"]\n")
	return b.String(), nil
}

// recipeFileError names the file that holds the recipe, so the person can fix it.
// A built-in recipe has an arch entry for every arch op builds for.
func recipeFileError(stateDir string, t Template, res software.Resolved, err error) error {
	err = fmt.Errorf("software %q: %w", res.Name, err)
	switch res.Source {
	case software.SourceTemplate:
		return &software.FileError{Path: Path(stateDir, t.Name), Err: err}
	case software.SourceUser:
		return &software.FileError{Path: software.UserPath(stateDir), Err: err}
	}
	return err
}

// opDigest is the SHA-256 of the Linux op build an image for arch would carry, "none" when there is none.
func opDigest(arch string) string {
	self, err := os.Executable()
	if err != nil {
		return "none"
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	path, err := install.Find("", self, transport.Platform{OS: "linux", Arch: arch})
	if err != nil {
		return "none"
	}
	f, sum, err := install.Open(path)
	if err != nil {
		return "none"
	}
	f.Close()
	return sum
}
