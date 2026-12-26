// feature: B03
// cli: node ls

package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// nestedProbe is true when the row of node name is nested, follows the row of node parent, and no top-level row sits between them.
const nestedProbe = `([name, parent]) => {
	const kids = [...document.querySelectorAll(".nodes > *")];
	const at = n => kids.findIndex(r => r.classList.contains("nrow") && r.querySelector(".nn").textContent === n);
	const i = at(name), p = at(parent);
	if (i < 0 || p < 0 || i < p) return false;
	const row = kids[i];
	const between = kids.slice(p + 1, i).some(r => r.classList.contains("nrow") && !r.classList.contains("nested"));
	return row.classList.contains("nested") && !between && row.querySelector(".light").classList.contains("idle");
}`

// kindProbe is true when the row of node name reads kind.
const kindProbe = `([name, kind]) => [...document.querySelectorAll(".nodes .nrow")].some(r => r.querySelector(".nn").textContent === name && r.querySelector(".nk").textContent === kind)`

// offerCloudHV has chief make driver:cloudhv node's vm engine, with a stub script that nothing runs, until cleanup.
func offerCloudHV(t *testing.T, chief *fx.Node, node string) {
	t.Helper()
	stub := filepath.Join(chief.Home, ".op", "drivers", "cloudhv")
	if _, err := os.Stat(stub); os.IsNotExist(err) {
		if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(stub) })
	}
	chief.MustOp(t, "node", "set", node, "--offers", "container=driver:docker,vm=driver:cloudhv")
	t.Cleanup(func() { chief.MustOp(t, "node", "set", node, "--offers", "container=driver:docker") })
}

// setContainerRow drops the fixture's node row of name, adds a container row for it on driver:cloudhv when add is set, in the hosts.json under home and restores the original on cleanup.
func setContainerRow(t *testing.T, home, name string, add bool) {
	t.Helper()
	path := filepath.Join(home, ".op", "hosts.json")
	orig, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var file struct {
		Hosts []map[string]any `json:"hosts"`
	}
	if len(orig) > 0 {
		if err := json.Unmarshal(orig, &file); err != nil {
			t.Fatal(err)
		}
	}
	file.Hosts = slices.DeleteFunc(file.Hosts, func(h map[string]any) bool { return h["name"] == name })
	if add {
		file.Hosts = append(file.Hosts, map[string]any{
			"name": name, "kind": "container",
			"container": map[string]any{"template": "optest", "template_revision": "1", "image": "optest", "lifetime": "persistent", "runtime": "driver:cloudhv", "mounts": []any{}},
		})
	}
	b, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if orig == nil {
			os.Remove(path)
		} else {
			os.WriteFile(path, orig, 0o600)
		}
	})
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// setPeerWorkerRecord writes op1's peer-workers.json with host recorded as run by node, and removes it on cleanup.
func setPeerWorkerRecord(t *testing.T, home, host, node string) {
	t.Helper()
	path := filepath.Join(home, ".op", "peer-workers.json")
	b, err := json.Marshal(map[string]any{host: map[string]any{"host": host, "node": node, "name": host, "runtime": "driver:docker", "mounts": []any{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(path) })
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestPageNodesNested: a peer listed as a container node in this node's hosts.json is drawn inside the local node's group in By node, indented,
// and the host row's box count button, added while the page is open, folds and unfolds it;
// a peer listed as one in another peer's hosts.json is drawn inside that peer's group.
// A row on the engine its node offers for vm, driver:cloudhv, reads vm, from this node's hosts.json or the peer's hello.
// The hosts.json edits are node-wide, so the views and cases run one after the other.
func TestPageNodesNested(t *testing.T) {
	f := fx.Load(t)
	op1, op2, op3 := f.Node(0), f.Node(1), f.Node(2)
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			for _, c := range []struct{ name, home, parent string }{
				{"local", op1.Home, "local"},
				{"peer", op2.Home, op2.Name},
				{"record", "", op2.Name},
			} {
				t.Run(c.name, func(t *testing.T) {
					if c.home != op1.Home {
						setContainerRow(t, op1.Home, op3.Name, false)
					}
					switch c.name {
					case "local":
						offerCloudHV(t, op1, "local")
					case "peer":
						offerCloudHV(t, op1, op2.Name)
					}
					var tab *page.Tab
					if c.name == "local" {
						// the page is open before op3 nests, so the host row gains its box button while drawn
						tab = v.Open(t)
						tab.Tap(t, `.treesw [data-mode="node"]`)
						tab.Wait(t, `(n) => [...document.querySelectorAll(".nodes .nrow:not(.nested) .nn")].some(e => e.textContent === n)`, op3.Name)
					}
					if c.home == "" {
						setPeerWorkerRecord(t, op1.Home, op3.Name, op2.Name)
					} else {
						setContainerRow(t, c.home, op3.Name, true)
					}
					if tab == nil {
						tab = v.Open(t)
						tab.Tap(t, `.treesw [data-mode="node"]`)
					}
					tab.Wait(t, `(a) => (`+nestedProbe+`)(a)`, []string{op3.Name, c.parent})
					if c.home != "" {
						tab.Wait(t, `(a) => (`+kindProbe+`)(a)`, []string{op3.Name, "vm"})
					}
					if c.name == "local" {
						tab.Tap(t, `.nodes .nrow .boxes[aria-label="Fold local"]`)
						tab.Wait(t, `(n) => ![...document.querySelectorAll(".nodes .nrow .nn")].some(e => e.textContent === n)`, op3.Name)
						tab.Tap(t, `.nodes .nrow .boxes[aria-label="Expand local"]`)
						tab.Wait(t, `(a) => (`+nestedProbe+`)(a)`, []string{op3.Name, c.parent})
					}
				})
			}
		})
	}
}
