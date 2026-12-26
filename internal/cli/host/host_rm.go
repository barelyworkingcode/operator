package host

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/vault"

	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	topicpkg "barelyworkingcode/operator/internal/topic"
)

func hostRm(deps base.Deps) func(base.Call) (base.Result, error) { return hostRmWith(deps, true) }

// hostRmWith is hostRm; ask false leaves out the owner's Allow, for a node that a chief's answer already covers.
func hostRmWith(deps base.Deps, ask bool) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		ctx := context.Background()
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return base.Result{}, err
		}
		h, found := file.Find(name)
		if _, destroy := c.Flags["--destroy"]; destroy && ask && !(found && ownWorker(deps, c, h)) {
			if err := link.AllowSensitive(deps, c, "op container rm "+name+" --destroy"); err != nil {
				return base.Result{}, err
			}
		}
		if found && h.Kind == hosts.KindNode {
			return hostRmNode(deps, c, h)
		}
		if found && h.Kind == hosts.KindContainer {
			_, _ = hostenv.ReapProjects(ctx, deps)
		}
		unlock, err := projecthost.Lock(ctx, deps.StateDir)
		if err != nil {
			return base.Result{}, base.Failed("check that the state folder is writable", "cannot take the launch lock: %v", err)
		}
		defer unlock()
		file, err = hostenv.HostLoad(deps)
		if err != nil {
			return base.Result{}, err
		}
		_, found = file.Find(name)
		_, destroy := c.Flags["--destroy"]
		if !found && destroy {
			return hostRmDevice(deps, ctx, c, name)
		}
		h, err = hostenv.HostFind(file, name, "rm")
		if err != nil {
			if !found {
				return base.Result{}, &base.Error{Message: err.Error(), Code: base.CodeNotFound,
					Hint: "run: op node ls; a tailnet device with no host entry goes with: op container rm " + name + " --destroy"}
			}
			return base.Result{}, err
		}
		if h.Kind == hosts.KindContainer && container.Retired(h.Container.RuntimeName()) {
			return hostRmRetired(deps, h)
		}
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			return base.Result{}, err
		}
		if err := hostenv.RuntimeCheck(ctx, rt); err != nil {
			return base.Result{}, err
		}
		if destroy {
			question := fmt.Sprintf("remove host %s and its volume %s for good?", name, h.Container.Volume)
			if h.Container.DeviceID != "" {
				question = fmt.Sprintf("remove host %s, its volumes and its tailnet device for good?", name)
			}
			if err := base.Confirm(deps, c, "container rm --destroy", question, "pass --yes to confirm: op container rm "+name+" --destroy --yes"); err != nil {
				return base.Result{}, err
			}
		}
		return hostRemove(deps, ctx, h, destroy, "rm")
	}
}

// hostRmRetired drops the row of a host whose engine op no longer has. It makes no engine call: the container and its volumes stay as they are.
func hostRmRetired(deps base.Deps, h hosts.Host) (base.Result, error) {
	if err := hosts.Remove(deps.StateDir, h.Name); err != nil {
		return base.Result{}, base.Failed("check that "+hosts.Path(deps.StateDir)+" is writable, then run: op container rm "+h.Name,
			"cannot remove the entry for host %q: %v", h.Name, err)
	}
	text := fmt.Sprintf("removed host %s; its %s container and volumes were left as they are\n", h.Name, h.Container.RuntimeName())
	return base.Result{Text: text, Data: hostGone{Host: h.Name, Destroyed: hostDestroyed{RegistryEntry: true}}}, nil
}

// hostRmDevice is rm --destroy for a name with no host entry: it removes the tailnet device op-<name>.
// It works without an installed container runtime.
func hostRmDevice(deps base.Deps, ctx context.Context, c base.Call, name string) (base.Result, error) {
	device := mesh.DevicePrefix + name
	none := &base.Error{Message: fmt.Sprintf("host %q: no host entry and no tailnet device %s", name, device), Hint: "run: op node ls", Code: base.CodeNotFound}
	if _, ok, err := mesh.LoadConfig(deps.StateDir); err != nil {
		return base.Result{}, base.Failed("fix "+deps.StateDir+"/mesh.json, then run the command again", "%v", err)
	} else if !ok {
		return base.Result{}, none
	}
	res, err := link.AskPeers(ctx, deps, c.Trace)
	if err != nil {
		return base.Result{}, err
	}
	device = exactOrPrefixed(res.Peers, name)
	var match []mesh.PeerInfo
	for _, p := range res.Peers {
		if p.Device == device {
			match = append(match, p)
		}
	}
	switch {
	case len(match) == 0:
		return base.Result{}, none
	case len(match) > 1:
		ids := make([]string, len(match))
		for i, p := range match {
			ids[i] = p.ID
		}
		return base.Result{}, base.Failed("delete the extra device in the admin console", "%d tailnet devices are named %s (ids %s)", len(match), device, strings.Join(ids, ", "))
	}
	p := match[0]
	if p.State == "online" {
		return base.Result{}, base.Failed("stop the node on "+device+" first (op node down there), then run: op container rm "+device+" --destroy --yes"+duplicateHint(res.Peers, p),
			"tailnet device %s is online", device)
	}
	if p.ID == "" {
		return base.Result{}, base.Failed("delete the device "+device+" in the admin console", "tailnet device %s has no id to delete it by", device)
	}
	if err := base.Confirm(deps, c, "container rm --destroy", fmt.Sprintf("remove the tailnet device %s for good?", device),
		"pass --yes to confirm: op container rm "+name+" --destroy --yes"); err != nil {
		return base.Result{}, err
	}
	if err := vault.HostDeleteDevice(ctx, deps, name, p.ID); err != nil {
		return base.Result{}, err
	}
	id := p.ID
	gone := hostGone{Host: name, Destroyed: hostDestroyed{Device: &id}}
	text := fmt.Sprintf("no host entry named %s\ndeleted tailnet device %s (id %s)\n", name, device, id)
	return base.Result{Text: text, Data: gone}, nil
}

// exactOrPrefixed picks the device a name addresses: a device named exactly so, else op-<name>.
func exactOrPrefixed(peers []mesh.PeerInfo, name string) string {
	if slices.ContainsFunc(peers, func(p mesh.PeerInfo) bool { return p.Device == name }) {
		return name
	}
	return mesh.DevicePrefix + name
}

// duplicateHint names every device that answers to the online device's node name, so the owner sees which one is stale.
func duplicateHint(peers []mesh.PeerInfo, p mesh.PeerInfo) string {
	if !p.Duplicate {
		return ""
	}
	var devs []string
	for _, q := range peers {
		if q.Name == p.Name && q.Duplicate {
			devs = append(devs, q.Device)
		}
	}
	return " (devices answering to " + p.Name + ": " + strings.Join(devs, ", ") + ")"
}

// hostRemove stops a running container, destroys it, optionally removes the
// volume, then drops the entry. The answer names only what existed and went.
func hostRemove(deps base.Deps, ctx context.Context, h hosts.Host, destroyVolume bool, verb string) (base.Result, error) {
	rt, err := hostenv.HostRuntime(deps, h)
	if err != nil {
		return base.Result{}, err
	}
	name := h.Name
	state, err := hostenv.HostOwnedState(ctx, rt, h)
	if err != nil {
		return base.Result{}, err
	}
	gone := hostGone{Host: name, Destroyed: hostDestroyed{RegistryEntry: true}}
	var text strings.Builder
	dropIdentity := destroyVolume || (verb == "rm" && h.Container.Worker)
	if dev := h.Container.DeviceID; dropIdentity && dev != "" {
		// First: a failure here removes nothing, and the entry keeps the id for the next try.
		if err := vault.HostDeleteDevice(ctx, deps, h.Name, h.Container.DeviceID); err != nil {
			return base.Result{}, err
		}
		gone.Destroyed.Device = &dev
		fmt.Fprintf(&text, "deleted tailnet device %s\n", dev)
	}
	if state != "missing" {
		if state == "running" && h.Container.NodeMain {
			hostenv.HostNodeDown(ctx, deps, h, "container "+verb, "")
			if next, err := hostenv.HostState(ctx, rt, name); err == nil {
				state = next
			}
		}
		if state == "running" {
			if err := rt.Stop(ctx, name); err != nil {
				return base.Result{}, hostenv.HostRuntimeError(rt, err)
			}
			fmt.Fprintf(&text, "stopped container %s\n", name)
		}
		if state != "missing" {
			if err := rt.Destroy(ctx, name); err != nil && !errors.Is(err, container.ErrNotFound) {
				return base.Result{}, hostenv.HostRuntimeError(rt, err)
			}
			gone.Destroyed.Container = &name
			fmt.Fprintf(&text, "destroyed container %s\n", name)
		}
	}
	for _, v := range []struct {
		name      string
		destroy   bool
		destroyed **string
		kept      **string
	}{
		{h.Container.Volume, destroyVolume, &gone.Destroyed.Volume, &gone.Kept.Volume},
		{h.Container.NodeVolume, dropIdentity, &gone.Destroyed.NodeVolume, &gone.Kept.NodeVolume},
	} {
		vol := v.name
		if vol == "" {
			continue
		}
		if !v.destroy {
			*v.kept = &vol
			fmt.Fprintf(&text, "kept volume %s\n", vol)
			continue
		}
		vs, err := removeOurVolume(ctx, rt, vol)
		if err != nil {
			return base.Result{}, hostenv.HostRuntimeError(rt, err)
		}
		switch vs {
		case container.VolumeOurs:
			*v.destroyed = &vol
			fmt.Fprintf(&text, "destroyed volume %s\n", vol)
		case container.VolumeForeign:
			*v.kept = &vol
			fmt.Fprintf(&text, "kept volume %s, which op did not create\n", vol)
		}
	}
	if err := hosts.Remove(deps.StateDir, name); err != nil {
		return base.Result{}, base.Failed("check that "+hosts.Path(deps.StateDir)+" is writable, then run: op container "+verb+" "+name,
			"cannot remove the entry for host %q: %v", name, err)
	}
	fmt.Fprintf(&text, "removed host %s\n", name)
	if p := h.Container.Project; p != "" {
		fmt.Fprintf(&text, "project %s keeps its record; its next launch makes a new container\n", p)
	}
	return base.Result{Text: text.String(), Data: gone}, nil
}

// workerDestroyer is who calls, for a worker destroy that needs no owner Allow, as the local node rates the caller:
// chief for the root chief, topic for a topic's PM. Both are zero for anyone else or when the node cannot say.
func workerDestroyer(deps base.Deps, c base.Call) (chief bool, topic string) {
	conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
	if err != nil {
		return false, ""
	}
	defer conn.Close()
	who := conn.Hello.Caller
	if who.Role != protocol.RoleChief {
		return false, ""
	}
	if !who.Lead {
		return true, ""
	}
	var rec topicpkg.Record
	if conn.Call(context.Background(), "topic.show", session.TopicParams{}, &rec) != nil {
		return false, ""
	}
	return false, rec.ID
}

// ownWorker is true when h is a worker container row the caller may destroy with no owner Allow.
func ownWorker(deps base.Deps, c base.Call, h hosts.Host) bool {
	if h.Kind != hosts.KindContainer || h.Container == nil || !h.Container.Worker {
		return false
	}
	chief, topic := workerDestroyer(deps, c)
	return chief || topic != "" && topic == h.Container.Topic
}
