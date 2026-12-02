package node

import "context"

// Watcher is an optional Service method: a loop that runs for the life of the node.
type Watcher interface {
	Watch(ctx context.Context)
}

func startWatchers(ctx context.Context, opts Options) {
	for _, s := range opts.Services {
		if w, ok := s.(Watcher); ok {
			go w.Watch(ctx)
		}
	}
}
