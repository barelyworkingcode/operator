package session

import "strings"

// redactLaunch scrubs a launch line or a prompt head before it is shown or sent: a KEY=value
// token whose key names a secret, the value after a flag that does, and a bare secret string.
func redactLaunch(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = redactLine(line)
	}
	return strings.Join(lines, "\n")
}

func redactLine(line string) string {
	fields := strings.Fields(line)
	for i, f := range fields {
		if k, v, ok := strings.Cut(f, "="); ok {
			if secretName(k) || secretValue(v) {
				fields[i] = k + "=[redacted]"
			}
			continue
		}
		switch {
		case secretValue(f):
			fields[i] = "[redacted]"
		case strings.EqualFold(f, "bearer") && i+1 < len(fields):
			fields[i+1] = "[redacted]"
		case strings.HasPrefix(f, "-") && secretName(strings.TrimLeft(f, "-")) && i+1 < len(fields):
			fields[i+1] = "[redacted]"
		}
	}
	return strings.Join(fields, " ")
}

// secretName reports a key or flag name that names a secret.
func secretName(name string) bool {
	l := strings.ToLower(name)
	return strings.Contains(l, "token") || strings.Contains(l, "secret") || strings.Contains(l, "key") || strings.Contains(l, "password")
}

// secretValue reports a bare secret string: sk-…, ghp_… or Bearer …
func secretValue(v string) bool {
	return strings.HasPrefix(v, "sk-") || strings.HasPrefix(v, "ghp_")
}

// redactArgv scrubs an argument vector. Each argument is scrubbed alone, and the value in the
// argument after a flag that names a secret (--api-key abc) is replaced too.
func redactArgv(argv []string) {
	for i, arg := range argv {
		if i > 0 && (argvSecretFlag(argv[i-1]) || strings.EqualFold(argv[i-1], "bearer")) {
			argv[i] = "[redacted]"
			continue
		}
		argv[i] = redactLaunch(arg)
	}
}

// argvSecretFlag reports a flag with no inline value whose name is a secret.
func argvSecretFlag(arg string) bool {
	return strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=") && secretName(strings.TrimLeft(arg, "-"))
}
