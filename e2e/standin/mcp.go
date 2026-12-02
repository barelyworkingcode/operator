package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
)

// The stand-in's fake MCP server, selected by `standin mcp [--pid-file <path>] [--context-schema]`. It speaks MCP over stdio
// with one JSON message per line and offers three tools: read_note is annotated readOnlyHint, write_note
// has no annotations, fetch_page is annotated openWorldHint. A tool call answers `<tool> <arguments>` as
// text, plus ` _meta=<raw>` when the call carried _meta. --pid-file gets the process id, so a test can kill the server and watch the node restart it.
// It runs from init so that the stand-in's own main stays untouched; it never returns.
func init() {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		runMCP(os.Args[2:])
		os.Exit(0)
	}
}

const mcpTools = `[` +
	`{"name":"read_note","description":"Read a note.","inputSchema":{"type":"object","properties":{"title":{"type":"string"}}},"annotations":{"readOnlyHint":true}},` +
	`{"name":"write_note","description":"Write a note.","inputSchema":{"type":"object","properties":{"title":{"type":"string"},"text":{"type":"string"}}}},` +
	`{"name":"fetch_page","description":"Fetch a page from the open web.","inputSchema":{"type":"object","properties":{"url":{"type":"string"}}},"annotations":{"openWorldHint":true}}` +
	`]`

const mcpContextSchema = `,"contextSchemaVersion":2,"contextSchema":{` +
	`"mail_accounts":{"scope":"restrict","applies_to":["read_note"]},` +
	`"calendars":{"scope":"restrict","applies_to":["write_note"]}` +
	`}`

type mcpRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func runMCP(args []string) {
	var contextSchema bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--pid-file":
			if i+1 < len(args) {
				i++
				if err := os.WriteFile(args[i], []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
					fmt.Fprintln(os.Stderr, "standin mcp:", err)
					os.Exit(2)
				}
			}
		case "--context-schema":
			contextSchema = true
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	out := bufio.NewWriter(os.Stdout)
	reply := func(id json.RawMessage, result string) {
		fmt.Fprintf(out, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", id, result)
		out.Flush()
	}
	for sc.Scan() {
		var req mcpRequest
		if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue
		}
		switch req.Method {
		case "initialize":
			extra := ""
			if contextSchema {
				extra = mcpContextSchema
			}
			reply(req.ID, `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"standin-mcp","version":"1"`+extra+`}}`)
		case "tools/list":
			reply(req.ID, `{"tools":`+mcpTools+`}`)
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
				Meta      json.RawMessage `json:"_meta"`
			}
			_ = json.Unmarshal(req.Params, &p)
			echo := p.Name + " " + string(p.Arguments)
			if len(p.Meta) > 0 {
				echo += " _meta=" + string(p.Meta)
			}
			text, _ := json.Marshal(echo)
			reply(req.ID, `{"content":[{"type":"text","text":`+string(text)+`}],"isError":false}`)
		case "ping":
			reply(req.ID, `{}`)
		default:
			fmt.Fprintf(out, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}`+"\n", req.ID)
			out.Flush()
		}
	}
}
