package main

import (
	"encoding/json"
	"os"
	"strings"
)

// envFileEnv names a file that gets the environment of each launch as one JSON object per line, so a
// test reads what the node handed the harness.
const envFileEnv = "STANDIN_ENV_FILE"

func recordEnv() {
	path := os.Getenv(envFileEnv)
	if path == "" {
		return
	}
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	b, err := json.Marshal(env)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}
