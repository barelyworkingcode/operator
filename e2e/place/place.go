// Package place runs the test box on a container runtime.
package place

import (
	"context"
	"fmt"
	"io"
	"time"
)

type Mount struct {
	Host, Box string
	ReadOnly  bool
}

type Spec struct {
	RunID  string
	Mounts []Mount
	Labels map[string]string
	// Browser runs the box from the browser image (WebKit); EnsureImage(ctx, true) must have built it.
	Browser bool
	// Chromium runs it from the variant with Chromium too; EnsureImage(ctx, true, true) must have built it.
	Chromium bool
	// Keep leaves the box running after fn and prints its id; the caller removes it.
	Keep bool
}

type Place interface {
	Name() string
	// EnsureImage builds the box image, and with browser the browser image on top of it (with chromium, the variant that also has Chromium); it returns the tag to run.
	EnsureImage(ctx context.Context, browser, chromium bool) (string, error)
	Up(ctx context.Context, s Spec) (Box, error)
	// Prune removes every container labelled optest.run (only run, when set) and returns how many it removed.
	Prune(ctx context.Context, run string) (int, error)
}

type Box interface {
	Exec(ctx context.Context, argv []string, env []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)
	Down(ctx context.Context) error
	ID() string
}

// WithBox brings a box up, runs fn, and always removes the box afterwards: on fn's error, on a panic,
// on a cancelled ctx, and when Up itself fails half-way. Teardown uses its own context.
func WithBox(ctx context.Context, p Place, s Spec, fn func(Box) error) (err error) {
	down := func() {
		t := time.Now()
		defer func() { fmt.Printf("down %.1fs\n", time.Since(t).Seconds()) }()
		dctx, c := context.WithTimeout(context.Background(), 60*time.Second)
		defer c()
		if _, perr := p.Prune(dctx, s.RunID); perr != nil && err == nil {
			err = perr
		}
	}
	var box Box
	defer func() {
		if s.Keep && box != nil {
			fmt.Printf("kept box %s\n", box.ID())
			return
		}
		down()
	}()
	box, err = p.Up(ctx, s)
	if err != nil {
		return err
	}
	return fn(box)
}
