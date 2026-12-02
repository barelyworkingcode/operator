package peerworkers

import (
	"barelyworkingcode/operator/internal/hosts"
)

// Place is the host the allowed-hosts list compares for a session on host, and the project the host records:
// a container host of this machine (hosts.json row of a worker container or of a project's container) is
// "local" with its container's project; a peer worker container (peerworkers record) is its node with
// project ""; any other host is itself with project "".
func Place(stateDir, host string) (place, project string, err error) {
	if host == hosts.Local {
		return host, "", nil
	}
	file, err := hosts.Load(stateDir)
	if err != nil {
		return "", "", err
	}
	if row, found := file.Find(host); found && row.Container != nil && (row.Container.Worker || row.Container.Project != "") {
		return hosts.Local, row.Container.Project, nil
	}
	record, ok, err := Find(stateDir, host)
	if err != nil {
		return "", "", err
	}
	if ok {
		return record.Node, "", nil
	}
	return host, "", nil
}
