package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/peernet"
)

const (
	statusMCPMaxBody      = 64 << 10
	statusMCPProtoVersion = "2025-06-18"
)

func init() {
	statusMCPRoute = func(mux *http.ServeMux, m *Manager, filter statusFilter, allowSend bool, send statusSendFunc, lookup func(peernet.Identity, string) externalReply) {
		mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
			m.handleStatusMCP(w, r, filter, allowSend, send, lookup)
		})
	}
}

type statusMCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type statusMCPResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *statusMCPError `json:"error,omitempty"`
}

type statusMCPError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (m *Manager) handleStatusMCP(w http.ResponseWriter, r *http.Request, filter statusFilter, allowSend bool, send statusSendFunc, lookup func(peernet.Identity, string) externalReply) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, statusMCPMaxBody))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeStatusJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
			return
		}
		writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	var req statusMCPRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&req); err != nil {
		writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	if len(bytes.TrimSpace(req.ID)) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		writeStatusJSON(w, http.StatusOK, statusMCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": statusMCPProtoVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "op-status", "version": buildinfo.Version},
			},
		})
	case "tools/list":
		tools := []map[string]any{{
			"name":        "get_status",
			"description": "Read-only scrubbed status of open and recently completed topics, active goals, pending questions, and live session counts.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
			"annotations": map[string]any{
				"readOnlyHint": true,
			},
		}}
		if allowSend {
			tools = append(tools, map[string]any{
				"name":        "send_to_chief",
				"description": "Send an untrusted message to the root chief session. With wait_seconds above 0 the call waits for the chief's reply to this message: replied, pending (collect it with get_external_reply), expired, or busy.",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"text":            map[string]any{"type": "string", "maxLength": statusSendMaxBytes},
						"wait_seconds":    map[string]any{"type": "integer", "minimum": 0, "maximum": statusWaitMaxSeconds},
						"idempotency_key": map[string]any{"type": "string", "maxLength": statusKeyMaxBytes},
					},
					"required":             []string{"text"},
					"additionalProperties": false,
				},
			}, map[string]any{
				"name":        "get_external_reply",
				"description": "Read the state of a message sent with send_to_chief: pending, replied or expired. Only the peer that sent the id sees its reply.",
				"inputSchema": map[string]any{
					"type":                 "object",
					"properties":           map[string]any{"id": map[string]any{"type": "string"}},
					"required":             []string{"id"},
					"additionalProperties": false,
				},
				"annotations": map[string]any{"readOnlyHint": true},
			})
		}
		writeStatusJSON(w, http.StatusOK, statusMCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": tools},
		})
	case "tools/call":
		m.handleStatusMCPCall(w, r, req, filter, allowSend, send, lookup)
	default:
		writeStatusJSON(w, http.StatusOK, statusMCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &statusMCPError{Code: -32601, Message: "method not found"},
		})
	}
}

func (m *Manager) handleStatusMCPCall(w http.ResponseWriter, r *http.Request, req statusMCPRequest, filter statusFilter, allowSend bool, send statusSendFunc, lookup func(peernet.Identity, string) externalReply) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(bytes.TrimSpace(req.Params)) == 0 || json.Unmarshal(req.Params, &params) != nil {
		writeStatusJSON(w, http.StatusOK, statusMCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &statusMCPError{Code: -32602, Message: "unknown tool"},
		})
		return
	}
	switch params.Name {
	case "get_status":
		if args := bytes.TrimSpace(params.Arguments); len(args) > 0 && !bytes.Equal(args, []byte("null")) {
			var empty struct{}
			if err := decodeStrictParams(args, &empty); err != nil {
				writeStatusJSON(w, http.StatusOK, statusMCPResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Error:   &statusMCPError{Code: -32602, Message: "get_status takes no arguments"},
				})
				return
			}
		}
		view, err := m.buildStatusView(filter)
		if err != nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &statusMCPError{Code: -32603, Message: "internal error"},
			})
			return
		}
		raw, err := json.Marshal(view)
		if err != nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &statusMCPError{Code: -32603, Message: "internal error"},
			})
			return
		}
		writeStatusJSON(w, http.StatusOK, statusMCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content":           []map[string]string{{"type": "text", "text": string(raw)}},
				"structuredContent": view,
				"isError":           false,
			},
		})
	case "send_to_chief":
		if !allowSend || send == nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &statusMCPError{Code: -32602, Message: "unknown tool"},
			})
			return
		}
		args := bytes.TrimSpace(params.Arguments)
		if len(args) == 0 || bytes.Equal(args, []byte("null")) {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &statusMCPError{Code: -32602, Message: "bad request"},
			})
			return
		}
		if !utf8.Valid(args) {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &statusMCPError{Code: -32602, Message: "invalid utf-8"},
			})
			return
		}
		var in statusSendBody
		if err := decodeStrictParams(args, &in); err != nil || in.Text == nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &statusMCPError{Code: -32602, Message: "bad request"},
			})
			return
		}
		res, _, sendErr := send(r.Context(), statusIdentityFromContext(r.Context()), in.req())
		if sendErr != nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &statusMCPError{Code: sendErr.MCPCode, Message: sendErr.Message},
			})
			return
		}
		raw, err := json.Marshal(res)
		if err != nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &statusMCPError{Code: -32603, Message: "internal error"},
			})
			return
		}
		writeStatusJSON(w, http.StatusOK, statusMCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content":           []map[string]string{{"type": "text", "text": string(raw)}},
				"structuredContent": res,
				"isError":           res.Status == "busy",
			},
		})
	case "get_external_reply":
		var in struct {
			ID *string `json:"id"`
		}
		if !allowSend || lookup == nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{JSONRPC: "2.0", ID: req.ID, Error: &statusMCPError{Code: -32602, Message: "unknown tool"}})
			return
		}
		if err := decodeStrictParams(bytes.TrimSpace(params.Arguments), &in); err != nil || in.ID == nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{JSONRPC: "2.0", ID: req.ID, Error: &statusMCPError{Code: -32602, Message: "bad request"}})
			return
		}
		res := lookup(statusIdentityFromContext(r.Context()), *in.ID)
		raw, err := json.Marshal(res)
		if err != nil {
			writeStatusJSON(w, http.StatusOK, statusMCPResponse{JSONRPC: "2.0", ID: req.ID, Error: &statusMCPError{Code: -32603, Message: "internal error"}})
			return
		}
		writeStatusJSON(w, http.StatusOK, statusMCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content":           []map[string]string{{"type": "text", "text": string(raw)}},
				"structuredContent": res,
				"isError":           false,
			},
		})
	default:
		writeStatusJSON(w, http.StatusOK, statusMCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &statusMCPError{Code: -32602, Message: "unknown tool"},
		})
	}
}
