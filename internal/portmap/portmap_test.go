package portmap

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"testing"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/serve"
)

type noPeers struct{}

func (noPeers) DialPeer(context.Context, string) (*client.Conn, error) {
	return nil, errors.New("none")
}

func accepts(addr string) bool {
	c, err := net.Dial("tcp", addr)
	if err == nil {
		c.Close()
	}
	return err == nil
}

// The [::1] socket is stood in for, so the test runs on a kernel without IPv6.
func TestDialLoopbackFallsBackToIPv6(t *testing.T) {
	var dialed []string
	answer := "[::1]:4200"
	old := dialTCP
	t.Cleanup(func() { dialTCP = old })
	dialTCP = func(_ context.Context, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		if addr != answer {
			return nil, errors.New("connection refused")
		}
		a, _ := net.Pipe()
		return a, nil
	}
	if c, err := dialLoopback(context.Background(), 4200); err != nil {
		t.Fatalf("dialLoopback: %v", err)
	} else {
		c.Close()
	}
	if want := []string{"127.0.0.1:4200", "[::1]:4200"}; !slices.Equal(dialed, want) {
		t.Fatalf("dialed %q, want %q", dialed, want)
	}
	dialed, answer = nil, "127.0.0.1:4200"
	if c, err := dialLoopback(context.Background(), 4200); err != nil {
		t.Fatalf("dialLoopback: %v", err)
	} else {
		c.Close()
	}
	if want := []string{"127.0.0.1:4200"}; !slices.Equal(dialed, want) {
		t.Fatalf("with 127.0.0.1 answering, dialed %q, want %q", dialed, want)
	}
}

// The [::1] listener is stood in for by a second 127.0.0.1 listener, so the test runs on a kernel without IPv6.
func TestAddListensOnBothLoopbacks(t *testing.T) {
	var bound []string
	old := listenTCP
	t.Cleanup(func() { listenTCP = old })
	listenTCP = func(network, addr string) (net.Listener, error) {
		bound = append(bound, addr)
		return net.Listen(network, "127.0.0.1:0")
	}
	s := &Service{Dial: noPeers{}}
	t.Cleanup(func() { s.Close(context.Background()) })
	p, _ := json.Marshal(AddParams{Map: Map{ID: "0a1b2c3d", Src: End{Node: "n1", Port: 4200}, Dst: End{Node: "n2", Port: 1}}, Side: sideSrc})
	if _, err := s.add(context.Background(), serve.Request{Params: p}); err != nil {
		t.Fatalf("port.add: %v", err)
	}
	h := s.maps["0a1b2c3d"]
	if want := []string{"127.0.0.1:4200", "[::1]:4200"}; !slices.Equal(bound, want) || len(h.lns) != 2 {
		t.Fatalf("bound %q, want %q", bound, want)
	}
	v4, v6 := h.lns[0].Addr().String(), h.lns[1].Addr().String()
	if !accepts(v4) || !accepts(v6) {
		t.Fatalf("after add: 127.0.0.1 accepts %v, [::1] stand-in accepts %v", accepts(v4), accepts(v6))
	}
	if _, err := s.rm(context.Background(), serve.Request{Params: json.RawMessage(`{"id":"0a1b2c3d"}`)}); err != nil {
		t.Fatalf("port.rm: %v", err)
	}
	if accepts(v4) || accepts(v6) {
		t.Fatalf("after rm: 127.0.0.1 accepts %v, [::1] stand-in accepts %v", accepts(v4), accepts(v6))
	}
}
