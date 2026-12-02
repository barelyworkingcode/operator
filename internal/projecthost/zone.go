package projecthost

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var zoneName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+\-]*(/[A-Za-z0-9_+\-]+){0,2}$`)

// HostZone is the host's IANA zone name, or "" when it has none a container can use. It reads $TZ,
// then the /etc/localtime link. "UTC" says nothing a container lacks.
func HostZone() string {
	return zoneFrom(os.Getenv("TZ"), func() string {
		p, err := filepath.EvalSymlinks("/etc/localtime")
		if err != nil {
			return ""
		}
		if _, after, ok := strings.Cut(p, "zoneinfo/"); ok {
			return after
		}
		return ""
	})
}

func zoneFrom(env string, link func() string) string {
	for _, z := range []string{strings.TrimPrefix(env, ":"), link()} {
		if z != "" && z != "UTC" && zoneName.MatchString(z) {
			return z
		}
	}
	return ""
}
