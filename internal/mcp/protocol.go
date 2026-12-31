// Package mcp implements a zero-dependency native Go Model Context Protocol
// (MCP) server over stdio for controlling authorized Linzhuo LAN devices under
// local human supervision.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

const (
	// DefaultProtocolVersion is the baseline MCP stdio protocol version.
	DefaultProtocolVersion = "2024-11-05"

	jsonRPCVersion = "2.0"

	// Standard JSON-RPC 2.0 error codes.
	errCodeParseError     = -32700
	errCodeInvalidRequest = -32600
	errCodeMethodNotFound = -32601
	errCodeInvalidParams  = -32602
	errCodeInternalError  = -32603

	// maxRPCMessageBytes caps a single stdio JSON-RPC line to protect memory.
	maxRPCMessageBytes = 8 << 20
)

var supportedProtocolVersions = map[string]bool{
	"2024-11-05": true,
	"2025-03-26": true,
	"2025-06-18": true,
}

// RPCRequest represents a JSON-RPC 2.0 request or notification received on stdio.
type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCResponse represents a JSON-RPC 2.0 response written to stdout.
type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError carries a structured JSON-RPC 2.0 error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// ToolAnnotations provides standardized MCP 2025-03-26+ behavioral hints so
// clients can auto-approve read-only inspection tools cleanly.
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// ToolDefinition describes one MCP tool exposed via tools/list.
type ToolDefinition struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema map[string]any   `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

// ContentBlock represents a single MCP tool output block (text or base64 image).
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// ToolResult is returned by tools/call.
type ToolResult struct {
	Content []ContentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

// TextBlock creates an MCP text content block.
func TextBlock(text string) ContentBlock {
	return ContentBlock{Type: "text", Text: text}
}

// ImageBlock creates an MCP base64 image content block.
func ImageBlock(base64Data, mimeType string) ContentBlock {
	return ContentBlock{Type: "image", Data: base64Data, MimeType: mimeType}
}

// ToolErrorResult returns a non-protocol tool failure result with IsError=true.
func ToolErrorResult(message string) ToolResult {
	return ToolResult{
		Content: []ContentBlock{TextBlock(message)},
		IsError: true,
	}
}

// ToolJSONResult serializes v as indented JSON inside an MCP text block.
func ToolJSONResult(v any) ToolResult {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ToolErrorResult(fmt.Sprintf("failed to encode response: %v", err))
	}
	return ToolResult{
		Content: []ContentBlock{TextBlock(string(data))},
	}
}

type initializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ClientInfo      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"clientInfo,omitempty"`
}

type initializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    serverCapabilities `json:"capabilities"`
	ServerInfo      serverInfo         `json:"serverInfo"`
	Instructions    string             `json:"instructions,omitempty"`
}

type serverCapabilities struct {
	Tools map[string]any `json:"tools"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// ToolHandler handles one MCP tools/call invocation.
type ToolHandler func(ctx context.Context, args json.RawMessage) (ToolResult, *RPCError)

// Transport serves MCP JSON-RPC 2.0 over newline-delimited stdio streams.
// Protocol messages are written exclusively to out; diagnostic output is
// routed exclusively to logOut so stdout is never corrupted.
type Transport struct {
	serverName    string
	serverVersion string
	instructions  string
	listTools     func() []ToolDefinition
	callTool      func(ctx context.Context, name string, args json.RawMessage) (ToolResult, *RPCError)
	redact        func(string) string
	logOut        io.Writer

	writeMu sync.Mutex
}

// NewTransport constructs an MCP stdio JSON-RPC 2.0 transport handler.
func NewTransport(
	name, version, instructions string,
	listTools func() []ToolDefinition,
	callTool func(ctx context.Context, name string, args json.RawMessage) (ToolResult, *RPCError),
	redact func(string) string,
	logOut io.Writer,
) *Transport {
	if name == "" {
		name = "linzhuo-mcp"
	}
	if version == "" {
		version = "0.0.0-dev"
	}
	if redact == nil {
		redact = RedactSecrets
	}
	if logOut == nil {
		logOut = io.Discard
	}
	return &Transport{
		serverName:    name,
		serverVersion: version,
		instructions:  instructions,
		listTools:     listTools,
		callTool:      callTool,
		redact:        redact,
		logOut:        logOut,
	}
}

// Serve reads newline-delimited JSON-RPC messages from in and writes responses
// to out until EOF or context cancellation.
func (t *Transport) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	type lineEvent struct {
		line []byte
		err  error
	}
	lines := make(chan lineEvent, 4)
	go func() {
		defer close(lines)
		reader := bufio.NewReaderSize(in, 64<<10)
		for {
			raw, err := readBoundedLine(reader, maxRPCMessageBytes)
			if len(raw) > 0 || err != nil {
				lines <- lineEvent{line: raw, err: err}
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-lines:
			if !ok {
				return nil
			}
			if ev.err != nil {
				if errors.Is(ev.err, io.EOF) {
					if len(bytes.TrimSpace(ev.line)) > 0 {
						t.handleRawLine(ctx, ev.line, out)
					}
					return nil
				}
				if errors.Is(ev.err, errLineTooLong) {
					_ = t.writeResponse(out, RPCResponse{
						JSONRPC: jsonRPCVersion,
						ID:      json.RawMessage("null"),
						Error:   &RPCError{Code: errCodeInvalidRequest, Message: "JSON-RPC message exceeds maximum allowed size"},
					})
					continue
				}
				return ev.err
			}
			t.handleRawLine(ctx, ev.line, out)
		}
	}
}

var errLineTooLong = errors.New("json-rpc line exceeds limit")

func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > limit {
				// Drain the remainder of the oversized line so subsequent requests parse cleanly.
				for isPrefix && err == nil {
					_, isPrefix, err = r.ReadLine()
				}
				return nil, errLineTooLong
			}
			buf = append(buf, frag...)
		}
		if err != nil {
			return buf, err
		}
		if !isPrefix {
			return buf, nil
		}
	}
}

func (t *Transport) handleRawLine(ctx context.Context, raw []byte, out io.Writer) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	var req RPCRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		_ = t.writeResponse(out, RPCResponse{
			JSONRPC: jsonRPCVersion,
			ID:      json.RawMessage("null"),
			Error:   &RPCError{Code: errCodeParseError, Message: "invalid JSON payload"},
		})
		return
	}
	resp := t.HandleRequest(ctx, req)
	if resp == nil {
		return
	}
	if err := t.writeResponse(out, *resp); err != nil {
		t.logf("failed to write MCP response: %v", err)
	}
}

// HandleRequest processes a single decoded JSON-RPC 2.0 request. Notifications
// (requests without an ID) return nil.
func (t *Transport) HandleRequest(ctx context.Context, req RPCRequest) *RPCResponse {
	isNotification := len(bytes.TrimSpace(req.ID)) == 0
	if req.JSONRPC != jsonRPCVersion || strings.TrimSpace(req.Method) == "" {
		if isNotification {
			return nil
		}
		id := req.ID
		if len(bytes.TrimSpace(id)) == 0 {
			id = json.RawMessage("null")
		}
		return &RPCResponse{
			JSONRPC: jsonRPCVersion,
			ID:      id,
			Error:   &RPCError{Code: errCodeInvalidRequest, Message: "invalid JSON-RPC 2.0 request"},
		}
	}

	switch req.Method {
	case "initialize":
		var params initializeParams
		if len(bytes.TrimSpace(req.Params)) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return errorResponse(req.ID, errCodeInvalidParams, "invalid initialize parameters")
			}
		}
		negotiated := DefaultProtocolVersion
		if supportedProtocolVersions[strings.TrimSpace(params.ProtocolVersion)] {
			negotiated = strings.TrimSpace(params.ProtocolVersion)
		}
		res := initializeResult{
			ProtocolVersion: negotiated,
			Capabilities:    serverCapabilities{Tools: map[string]any{"listChanged": true}},
			ServerInfo: serverInfo{
				Name:    t.serverName,
				Version: t.serverVersion,
			},
			Instructions: t.instructions,
		}
		if isNotification {
			return nil
		}
		return &RPCResponse{JSONRPC: jsonRPCVersion, ID: req.ID, Result: res}

	case "notifications/initialized", "notifications/cancelled":
		return nil

	case "ping":
		if isNotification {
			return nil
		}
		return &RPCResponse{JSONRPC: jsonRPCVersion, ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		if isNotification {
			return nil
		}
		tools := []ToolDefinition{}
		if t.listTools != nil {
			tools = t.listTools()
		}
		return &RPCResponse{
			JSONRPC: jsonRPCVersion,
			ID:      req.ID,
			Result: map[string]any{
				"tools": tools,
			},
		}

	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			if isNotification {
				return nil
			}
			return errorResponse(req.ID, errCodeInvalidParams, "tools/call requires a non-empty tool name")
		}
		if t.callTool == nil {
			if isNotification {
				return nil
			}
			return errorResponse(req.ID, errCodeInternalError, "tool dispatcher is not configured")
		}
		result, rpcErr := t.callTool(ctx, strings.TrimSpace(params.Name), params.Arguments)
		if isNotification {
			return nil
		}
		if rpcErr != nil {
			cleanErr := *rpcErr
			cleanErr.Message = t.redact(cleanErr.Message)
			return &RPCResponse{JSONRPC: jsonRPCVersion, ID: req.ID, Error: &cleanErr}
		}
		// Defense-in-depth redaction on every text block returned to the LLM.
		for i := range result.Content {
			if result.Content[i].Type == "text" {
				result.Content[i].Text = t.redact(result.Content[i].Text)
			}
		}
		return &RPCResponse{JSONRPC: jsonRPCVersion, ID: req.ID, Result: result}

	default:
		if isNotification {
			return nil
		}
		return errorResponse(req.ID, errCodeMethodNotFound, fmt.Sprintf("unsupported MCP method %q", req.Method))
	}
}

func errorResponse(id json.RawMessage, code int, msg string) *RPCResponse {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	return &RPCResponse{
		JSONRPC: jsonRPCVersion,
		ID:      id,
		Error:   &RPCError{Code: code, Message: msg},
	}
}

func (t *Transport) writeResponse(out io.Writer, resp RPCResponse) error {
	payload, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	_, err = out.Write(payload)
	return err
}

func (t *Transport) logf(format string, args ...any) {
	msg := t.redact(fmt.Sprintf(format, args...))
	_, _ = fmt.Fprintf(t.logOut, "[linzhuo-mcp] %s\n", msg)
}
