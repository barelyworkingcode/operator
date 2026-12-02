package cloudhv

import (
	"errors"
	"syscall"
)

// The cloudhv engine runs on Linux only; on Windows these keep the package building.

var errWindows = errors.New("the cloudhv engine runs on Linux only")

func newSession() *syscall.SysProcAttr                 { return nil }
func kill(int) error                                   { return errWindows }
func writePid(string, int) (string, error)             { return "", errWindows }
func (r *Runtime) pidMatches(string, int, string) bool { return false }
func (r *Runtime) vmmPid(string) (int, bool)           { return 0, false }
func (r *Runtime) alive(string) bool                   { return false }
func residentBytes(int) int64                          { return 0 }
func lockFile(string) (func(), error)                  { return nil, errWindows }
