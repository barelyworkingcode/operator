package chiefdir

import (
	"fmt"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/topic"
)

// TopicDir is <chief folder>/topics/<id>/, made with mode 0700, where a topic's chief runs.
func TopicDir(chiefDir, id string) (string, error) {
	if !topic.ValidID(id) {
		return "", fmt.Errorf("%q is not a topic id", id)
	}
	dir := filepath.Join(chiefDir, "topics", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	return dir, nil
}
