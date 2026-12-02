package node

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type hungService struct{}

func (hungService) Register(*serve.Server)      {}
func (hungService) Close(context.Context) error { select {} }

type captureLog struct {
	mu   sync.Mutex
	msgs []string
}

func (c *captureLog) Log(e telemetry.Entry) error {
	c.mu.Lock()
	c.msgs = append(c.msgs, e.Msg)
	c.mu.Unlock()
	return nil
}

func TestCloseServicesDeadlineExits(t *testing.T) {
	exited := make(chan int, 1)
	log := &captureLog{}
	go closeServicesByDeadline(context.Background(), []Service{hungService{}}, 50*time.Millisecond, log, func(code int) { exited <- code })
	select {
	case code := <-exited:
		log.mu.Lock()
		defer log.mu.Unlock()
		if code != 1 || len(log.msgs) != 1 || !strings.Contains(log.msgs[0], "hungService") {
			t.Fatalf("exit %d, log %q", code, log.msgs)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the node did not exit within the deadline")
	}
}
