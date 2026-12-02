package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/mcp"
)

const defaultProtocol = "2025-03-26"

// JSON-RPC 2.0 error codes.
const (
	rpcParse          = -32700
	rpcInvalidRequest = -32600
	rpcNoMethod       = -32601
	rpcInvalidParams  = -32602
	rpcServer         = -32000
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// bridge is op mcp bridge: a stdio MCP server for one MCP of the project's grants. It answers initialize itself
// and forwards tools/list and tools/call to this node's mcp.via.* methods. It never sees the credential: the
// node holds it.
func bridge(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if err := mcp.Validate(mcp.Entry{Name: name, Command: []string{"-"}}); err != nil {
			return base.Result{}, base.Usage("a name uses a-z, 0-9 and -", "%v", err)
		}
		b := &bridgeServer{deps: deps, call: c, mcp: name, out: deps.Stdout}
		return base.Result{}, b.run(deps.Stdin)
	}
}

type bridgeServer struct {
	deps base.Deps
	call base.Call
	mcp  string

	wmu sync.Mutex
	out io.Writer
}

func (b *bridgeServer) run(in io.Reader) error {
	br := bufio.NewReaderSize(in, 64<<10)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b.handle(line)
			}()
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return base.Failed("", "read stdin: %v", err)
		}
	}
}

func (b *bridgeServer) handle(line []byte) {
	var rq rpcRequest
	if err := json.Unmarshal(line, &rq); err != nil {
		b.reply(nil, nil, &rpcError{Code: rpcParse, Message: "parse error: the line is not JSON"})
		return
	}
	if rq.Method == "" || (rq.JSONRPC != "" && rq.JSONRPC != "2.0") {
		b.reply(rq.ID, nil, &rpcError{Code: rpcInvalidRequest, Message: "invalid request: a JSON-RPC 2.0 request object with a method is expected"})
		return
	}
	if len(rq.ID) == 0 {
		return // a notification takes no answer
	}
	switch rq.Method {
	case "initialize":
		b.initialize(rq)
	case "ping":
		b.reply(rq.ID, json.RawMessage(`{}`), nil)
	case "tools/list":
		b.toolsList(rq)
	case "tools/call":
		b.toolsCall(rq)
	default:
		b.reply(rq.ID, nil, &rpcError{Code: rpcNoMethod, Message: "method not found: " + rq.Method})
	}
}

func (b *bridgeServer) initialize(rq rpcRequest) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(rq.Params, &p)
	if p.ProtocolVersion == "" {
		p.ProtocolVersion = defaultProtocol
	}
	res, _ := json.Marshal(map[string]any{
		"protocolVersion": p.ProtocolVersion,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": "op-" + b.mcp, "version": "1"},
	})
	b.reply(rq.ID, res, nil)
}

func (b *bridgeServer) toolsList(rq rpcRequest) {
	var res mcp.ToolsResult
	if err := link.CallLocal(b.deps, b.call, "mcp.via.tools", mcp.ViaToolsParams{MCP: b.mcp}, &res); err != nil {
		b.reply(rq.ID, nil, &rpcError{Code: rpcServer, Message: failText(err)})
		return
	}
	tools := []json.RawMessage{}
	for _, g := range res.MCPs {
		if g.Name == b.mcp {
			tools = append(tools, g.Tools...)
		}
	}
	out, _ := json.Marshal(map[string]any{"tools": tools})
	b.reply(rq.ID, out, nil)
}

func (b *bridgeServer) toolsCall(rq rpcRequest) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(rq.Params, &p); err != nil || p.Name == "" {
		b.reply(rq.ID, nil, &rpcError{Code: rpcInvalidParams, Message: "invalid params: tools/call needs a tool name"})
		return
	}
	var res json.RawMessage
	err := link.CallLocal(b.deps, b.call, "mcp.via.call", mcp.ViaCallParams{MCP: b.mcp, Tool: p.Name, Arguments: p.Arguments}, &res)
	if err != nil {
		out, _ := json.Marshal(map[string]any{
			"content": []map[string]string{{"type": "text", "text": failText(err)}},
			"isError": true,
		})
		b.reply(rq.ID, out, nil)
		return
	}
	b.reply(rq.ID, res, nil)
}

// failText is the message the agent reads: what failed, then the hint.
func failText(err error) string {
	var be *base.Error
	if errors.As(err, &be) && be.Hint != "" {
		return be.Message + " (" + be.Hint + ")"
	}
	return err.Error()
}

func (b *bridgeServer) reply(id json.RawMessage, result json.RawMessage, e *rpcError) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	line, err := json.Marshal(rpcReply{JSONRPC: "2.0", ID: id, Result: result, Error: e})
	if err != nil {
		return
	}
	b.wmu.Lock()
	defer b.wmu.Unlock()
	_, _ = b.out.Write(append(line, '\n'))
}
