package page

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

//go:embed driver.js
var driverJS string

const watchdog = 60 * time.Second

type driver struct {
	cmd   *exec.Cmd
	in    *json.Encoder
	mu    sync.Mutex
	next  int
	wait  map[int]chan reply
	dead  error
	files string
}

type reply struct {
	ID       int             `json:"id"`
	OK       bool            `json:"ok"`
	Error    string          `json:"error"`
	Artifact string          `json:"artifact"`
	Tab      string          `json:"tab"`
	Value    json.RawMessage `json:"value"`
}

var drv *driver

func startDriver(core, engine string) (*driver, error) {
	f, err := os.CreateTemp("", "pagedriver-*.js")
	if err != nil {
		return nil, err
	}
	f.WriteString(driverJS)
	f.Close()
	node, err := exec.LookPath("node")
	if err != nil {
		node = "/usr/local/node/bin/node" // the box image's Node; box exec does not carry the image PATH
	}
	c := exec.Command(node, f.Name())
	c.Env = append(os.Environ(), "PW_CORE="+core, "PW_ENGINE="+engine, "LP_NUM_THREADS=0", "WEBKIT_SKIA_CPU_PAINTING_THREADS=1", "JSC_numberOfGCMarkers=1", "JSC_numberOfDFGCompilerThreads=1", "JSC_numberOfFTLCompilerThreads=1")
	c.Stderr = os.Stderr
	in, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, fmt.Errorf("start node: %w", err)
	}
	d := &driver{cmd: c, in: json.NewEncoder(in), wait: map[int]chan reply{}, files: f.Name()}
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var r reply
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				continue
			}
			d.mu.Lock()
			ch := d.wait[r.ID]
			delete(d.wait, r.ID)
			d.mu.Unlock()
			if ch != nil {
				ch <- r
			}
		}
		d.mu.Lock()
		d.dead = errors.New("the browser driver exited")
		for id, ch := range d.wait {
			ch <- reply{ID: id, Error: d.dead.Error()}
		}
		d.wait = map[int]chan reply{}
		d.mu.Unlock()
	}()
	// id 0 is the ready line.
	ready := make(chan reply, 1)
	d.wait[0] = ready
	select {
	case r := <-ready:
		if !r.OK {
			return nil, errors.New(r.Error)
		}
	case <-time.After(watchdog):
		c.Process.Kill()
		return nil, errors.New("the browser did not start in 60s")
	}
	return d, nil
}

// do sends one command and waits for its reply, at most the watchdog.
func (d *driver) do(cmd map[string]any) (reply, error) {
	d.mu.Lock()
	if d.dead != nil {
		d.mu.Unlock()
		return reply{}, d.dead
	}
	d.next++
	id := d.next
	cmd["id"] = id
	ch := make(chan reply, 1)
	d.wait[id] = ch
	err := d.in.Encode(cmd)
	d.mu.Unlock()
	if err != nil {
		return reply{}, err
	}
	select {
	case r := <-ch:
		return r, nil
	case <-time.After(watchdog):
		d.mu.Lock()
		delete(d.wait, id)
		d.mu.Unlock()
		return reply{}, fmt.Errorf("%v: no answer from the browser in %s", cmd["cmd"], watchdog)
	}
}

func (d *driver) stop() {
	d.do(map[string]any{"cmd": "quit"})
	d.cmd.Wait()
	os.Remove(d.files)
}
