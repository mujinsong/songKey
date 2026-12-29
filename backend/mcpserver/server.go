package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"songKey/dao"
	"strings"
	"sync"
	"time"
)

// Server implements the Model Context Protocol (MCP) over both Streamable HTTP and Stdio transports.
type Server struct {
	Graph       dao.GraphStore
	RDS         dao.RDSStore
	StorageMode string
	RDSOptional bool
	StartedAt   time.Time
}

// NewServer constructs an MCP Server wired to graph, rds, and storage mode metadata.
func NewServer(graph dao.GraphStore, rds dao.RDSStore, storageMode string) *Server {
	mode := strings.TrimSpace(storageMode)
	if mode == "" {
		mode = "memory"
	}
	return &Server{
		Graph:       graph,
		RDS:         rds,
		StorageMode: mode,
		StartedAt:   time.Now(),
	}
}

// HandleHTTPPayload processes a raw JSON-RPC 2.0 single request or batch array.
// When hasResponse is false (notification-only payloads), HTTP callers should respond with 202 Accepted.
func (s *Server) HandleHTTPPayload(ctx context.Context, body []byte) (respBytes []byte, hasResponse bool, errCode int) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return marshalError(nil, CodeParseError, "empty JSON-RPC payload", nil), true, CodeParseError
	}

	if !json.Valid(trimmed) {
		return marshalError(nil, CodeParseError, "malformed JSON-RPC payload", nil), true, CodeParseError
	}

	if trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return marshalError(nil, CodeParseError, "invalid JSON-RPC batch array", err.Error()), true, CodeParseError
		}
		if len(items) == 0 {
			return marshalError(nil, CodeInvalidRequest, "JSON-RPC batch array must not be empty", nil), true, CodeInvalidRequest
		}

		responses := make([]any, 0, len(items))
		for _, item := range items {
			respObj, ok, _ := s.handleSingle(ctx, item)
			if ok && respObj != nil {
				responses = append(responses, respObj)
			}
		}
		if len(responses) == 0 {
			return nil, false, 0
		}
		out, err := json.Marshal(responses)
		if err != nil {
			return marshalError(nil, CodeInternalError, "failed to encode batch response", err.Error()), true, CodeInternalError
		}
		return out, true, 0
	}

	if trimmed[0] != '{' {
		return marshalError(nil, CodeInvalidRequest, "JSON-RPC payload must be an object or array", nil), true, CodeInvalidRequest
	}

	respObj, ok, code := s.handleSingle(ctx, trimmed)
	if !ok || respObj == nil {
		return nil, false, 0
	}
	out, err := json.Marshal(respObj)
	if err != nil {
		return marshalError(nil, CodeInternalError, "failed to encode response", err.Error()), true, CodeInternalError
	}
	return out, true, code
}

// ServeStdio runs a newline-delimited JSON-RPC 2.0 MCP server reading from r and writing to w.
// All diagnostic logging MUST go to stderr so stdout carries strictly valid JSON-RPC frames.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	lines := make(chan []byte, 16)
	scanErr := make(chan error, 1)

	go func() {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		for scanner.Scan() {
			cp := append([]byte(nil), scanner.Bytes()...)
			select {
			case lines <- cp:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			scanErr <- err
		}
		close(lines)
	}()

	var writeMu sync.Mutex
	writeLine := func(data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if _, err := w.Write(data); err != nil {
			return err
		}
		_, err := w.Write([]byte("\n"))
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case line, ok := <-lines:
			if !ok {
				select {
				case err := <-scanErr:
					return err
				default:
					return nil
				}
			}
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			respBytes, hasResp, _ := s.HandleHTTPPayload(ctx, line)
			if hasResp && len(respBytes) > 0 {
				if err := writeLine(respBytes); err != nil {
					return err
				}
			}
		}
	}
}

func marshalError(id *json.RawMessage, code int, msg string, data any) []byte {
	out, err := json.Marshal(rpcErrorWire{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Error: &JSONRPCError{
			Code:    code,
			Message: msg,
			Data:    data,
		},
	})
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"internal error"}}`)
	}
	return out
}

func parseRequestID(raw json.RawMessage) (idPtr *json.RawMessage, omitted bool, valid bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, true, true
	}
	c := trimmed[0]
	if c == '"' || c == '-' || (c >= '0' && c <= '9') {
		cp := json.RawMessage(append([]byte(nil), trimmed...))
		return &cp, false, true
	}
	return nil, false, false
}

func (s *Server) handleSingle(ctx context.Context, raw json.RawMessage) (resp any, send bool, errCode int) {
	var req JSONRPCRequest
	var respID *json.RawMessage
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[mcp] recovered panic: %v", r)
			resp = rpcErrorWire{
				JSONRPC: JSONRPCVersion,
				ID:      respID,
				Error:   &JSONRPCError{Code: CodeInternalError, Message: fmt.Sprintf("internal error: %v", r)},
			}
			send = true
			errCode = CodeInternalError
		}
	}()

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return rpcErrorWire{
			JSONRPC: JSONRPCVersion,
			ID:      nil,
			Error:   &JSONRPCError{Code: CodeInvalidRequest, Message: "invalid JSON-RPC request object"},
		}, true, CodeInvalidRequest
	}

	if err := json.Unmarshal(trimmed, &req); err != nil {
		return rpcErrorWire{
			JSONRPC: JSONRPCVersion,
			ID:      nil,
			Error:   &JSONRPCError{Code: CodeInvalidRequest, Message: "invalid JSON-RPC request: " + err.Error()},
		}, true, CodeInvalidRequest
	}

	idPtr, idOmitted, idValid := parseRequestID(req.ID)
	if idValid && !idOmitted {
		respID = idPtr
	}

	// JSON-RPC responses sent by a peer/client (e.g. bidirectional stdio) must not trigger an error response.
	if req.JSONRPC == JSONRPCVersion && !idOmitted && strings.TrimSpace(req.Method) == "" && (len(bytes.TrimSpace(req.Result)) > 0 || req.Error != nil) {
		return nil, false, 0
	}

	if req.JSONRPC != JSONRPCVersion || strings.TrimSpace(req.Method) == "" {
		return rpcErrorWire{
			JSONRPC: JSONRPCVersion,
			ID:      respID,
			Error:   &JSONRPCError{Code: CodeInvalidRequest, Message: "jsonrpc='2.0' and non-empty method are required"},
		}, true, CodeInvalidRequest
	}

	// JSON-RPC notifications (ID omitted) must never produce a response.
	if idOmitted {
		return nil, false, 0
	}
	if !idValid {
		return rpcErrorWire{
			JSONRPC: JSONRPCVersion,
			ID:      nil,
			Error:   &JSONRPCError{Code: CodeInvalidRequest, Message: "request id must be a string or number"},
		}, true, CodeInvalidRequest
	}

	switch req.Method {
	case "initialize":
		res, rpcErr := s.handleInitialize(req.Params)
		if rpcErr != nil {
			return rpcErrorWire{JSONRPC: JSONRPCVersion, ID: respID, Error: rpcErr}, true, rpcErr.Code
		}
		return rpcSuccessWire{JSONRPC: JSONRPCVersion, ID: respID, Result: res}, true, 0

	case "ping":
		return rpcSuccessWire{JSONRPC: JSONRPCVersion, ID: respID, Result: map[string]any{}}, true, 0

	case "tools/list":
		return rpcSuccessWire{
			JSONRPC: JSONRPCVersion,
			ID:      respID,
			Result:  map[string]any{"tools": s.listTools()},
		}, true, 0

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if len(bytes.TrimSpace(req.Params)) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorWire{
					JSONRPC: JSONRPCVersion,
					ID:      respID,
					Error:   &JSONRPCError{Code: CodeInvalidParams, Message: "invalid tools/call params: " + err.Error()},
				}, true, CodeInvalidParams
			}
		}
		if strings.TrimSpace(params.Name) == "" {
			return rpcErrorWire{
				JSONRPC: JSONRPCVersion,
				ID:      respID,
				Error:   &JSONRPCError{Code: CodeInvalidParams, Message: "tool name is required"},
			}, true, CodeInvalidParams
		}
		toolRes, rpcErr := s.callTool(ctx, params.Name, params.Arguments)
		if rpcErr != nil {
			return rpcErrorWire{JSONRPC: JSONRPCVersion, ID: respID, Error: rpcErr}, true, rpcErr.Code
		}
		return rpcSuccessWire{JSONRPC: JSONRPCVersion, ID: respID, Result: toolRes}, true, 0

	case "resources/list":
		return rpcSuccessWire{
			JSONRPC: JSONRPCVersion,
			ID:      respID,
			Result:  map[string]any{"resources": s.listResources()},
		}, true, 0

	case "resources/templates/list":
		return rpcSuccessWire{
			JSONRPC: JSONRPCVersion,
			ID:      respID,
			Result:  map[string]any{"resourceTemplates": s.listResourceTemplates()},
		}, true, 0

	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if len(bytes.TrimSpace(req.Params)) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorWire{
					JSONRPC: JSONRPCVersion,
					ID:      respID,
					Error:   &JSONRPCError{Code: CodeInvalidParams, Message: "invalid resources/read params: " + err.Error()},
				}, true, CodeInvalidParams
			}
		}
		if strings.TrimSpace(params.URI) == "" {
			return rpcErrorWire{
				JSONRPC: JSONRPCVersion,
				ID:      respID,
				Error:   &JSONRPCError{Code: CodeInvalidParams, Message: "resource uri is required"},
			}, true, CodeInvalidParams
		}
		contents, rpcErr := s.readResource(ctx, params.URI)
		if rpcErr != nil {
			return rpcErrorWire{JSONRPC: JSONRPCVersion, ID: respID, Error: rpcErr}, true, rpcErr.Code
		}
		return rpcSuccessWire{
			JSONRPC: JSONRPCVersion,
			ID:      respID,
			Result:  map[string]any{"contents": contents},
		}, true, 0

	case "prompts/list":
		return rpcSuccessWire{
			JSONRPC: JSONRPCVersion,
			ID:      respID,
			Result:  map[string]any{"prompts": s.listPrompts()},
		}, true, 0

	case "prompts/get":
		var params struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if len(bytes.TrimSpace(req.Params)) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorWire{
					JSONRPC: JSONRPCVersion,
					ID:      respID,
					Error:   &JSONRPCError{Code: CodeInvalidParams, Message: "invalid prompts/get params: " + err.Error()},
				}, true, CodeInvalidParams
			}
		}
		if strings.TrimSpace(params.Name) == "" {
			return rpcErrorWire{
				JSONRPC: JSONRPCVersion,
				ID:      respID,
				Error:   &JSONRPCError{Code: CodeInvalidParams, Message: "prompt name is required"},
			}, true, CodeInvalidParams
		}
		promptRes, rpcErr := s.getPrompt(params.Name, params.Arguments)
		if rpcErr != nil {
			return rpcErrorWire{JSONRPC: JSONRPCVersion, ID: respID, Error: rpcErr}, true, rpcErr.Code
		}
		return rpcSuccessWire{JSONRPC: JSONRPCVersion, ID: respID, Result: promptRes}, true, 0

	default:
		return rpcErrorWire{
			JSONRPC: JSONRPCVersion,
			ID:      respID,
			Error:   &JSONRPCError{Code: CodeMethodNotFound, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}, true, CodeMethodNotFound
	}
}

func (s *Server) handleInitialize(rawParams json.RawMessage) (map[string]any, *JSONRPCError) {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if trimmed := bytes.TrimSpace(rawParams); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if trimmed[0] != '{' || json.Unmarshal(trimmed, &params) != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "initialize params must be a JSON object"}
		}
	}

	negotiated := DefaultProtocolVersion
	for _, v := range SupportedProtocolVersions {
		if params.ProtocolVersion == v {
			negotiated = v
			break
		}
	}

	return map[string]any{
		"protocolVersion": negotiated,
		"capabilities": map[string]any{
			"tools":     map[string]any{"listChanged": false},
			"resources": map[string]any{"subscribe": false, "listChanged": false},
			"prompts":   map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    "songkey",
			"version": "1.0.0",
		},
		"instructions": "songKey models database columns and logical/composite foreign-key relationships in a graph store. " +
			"Start by inspecting the schema via songkey_get_graph (with summary_only=true) or ingesting SQL DDL via songkey_import_ddl, " +
			"then call songkey_query_path or songkey_generate_sql using table.column names to compute degree-validated JOIN paths and executable SQL, " +
			"or songkey_impact_analysis before changing columns.",
	}, nil
}
