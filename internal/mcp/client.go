package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"

	"roboticus/internal/proc"
	"roboticus/internal/security"
	"roboticus/internal/version"
)

// Transport abstracts the JSON-RPC communication layer for MCP.
type Transport interface {
	Send(ctx context.Context, msg json.RawMessage) error
	Receive(ctx context.Context) (json.RawMessage, error)
	Close() error
}

// Connection represents an active MCP server connection.
type Connection struct {
	Name            string
	Tools           []ToolDescriptor
	ServerName      string
	ServerVersion   string
	ProtocolVersion string
	// ParallelToolCalls mirrors the server config; bridges read it to opt in to concurrent calls.
	ParallelToolCalls bool
	// Trusted mirrors the server config; bridges honor readOnlyHint/destructiveHint only when true.
	Trusted bool
	// allowlist is the server's tool_allowlist. When set, Tools holds only these tools and
	// CallTool refuses any other name. Empty means every tool the server lists.
	allowlist      []string
	transport      Transport
	onToolsChanged func()
	onDisconnect   func(error)
	recvCtx        context.Context
	recvCancel     context.CancelFunc
	receiverOnce   sync.Once
	closeOnce      sync.Once
	pendingMu      sync.Mutex
	pending        map[int64]chan callResult
	recvErrMu      sync.RWMutex
	recvErr        error
}

type callResult struct {
	result json.RawMessage
	err    error
}

// jsonRPCRequest is a JSON-RPC 2.0 request (with mandatory id).
type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// jsonRPCNotification is a JSON-RPC 2.0 notification (no id field).
// MCP spec: notifications MUST NOT include an "id" member.
type jsonRPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// jsonRPCResponse is a JSON-RPC 2.0 response.
type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// stderrBufferLimit is the maximum number of bytes retained from a child MCP
// server's stderr. The cap exists so a chatty child can't blow up memory; the
// most-recent N bytes are what's actionable for a startup failure (typically a
// Python traceback or Node error), so proc.Process keeps the tail.
const stderrBufferLimit = 8 * 1024

// StdioTransport communicates with an MCP server via subprocess stdin/stdout.
//
// Child-process lifecycle — spawn, bounded stderr capture, reap, ctx-bound
// kill, and drain-on-close — is owned by the shared internal/proc seam. This
// type adds only the JSON-RPC-over-stdio framing and the MCP-specific
// diagnostic. ChildDiagnostic() exposes the captured stderr + observed exit
// state so wrapping callers (ConnectStdio, the operator surface) can turn the
// notorious "mcp: initialize failed: EOF" (MCP release-blocker checklist item
// 4) into an actionable message instead of a contextless EOF.
type StdioTransport struct {
	proc *proc.Process
	mu   sync.Mutex // serializes stdin writes (one JSON-RPC message at a time)
}

// NewStdioTransport spawns a subprocess and connects via JSON-RPC over stdio.
// The child env is the scrubbed daemon environment (security.ChildEnv: the allowlist plus
// each passthrough name) merged with the configured env overrides, and its
// stderr is captured into a bounded ring — both owned by proc.Start. sandbox,
// when non-nil, confines the child before it starts (built from config via
// core.Config.SandboxApplier); a nil sandbox leaves the child unconfined.
func NewStdioTransport(command string, args []string, env map[string]string, passthrough []string, sandbox func(*exec.Cmd)) (*StdioTransport, error) {
	p, err := proc.Start(context.Background(), proc.Options{
		Command:     command,
		Args:        args,
		Env:         env,
		BaseEnv:     security.ChildEnv(os.Environ(), passthrough),
		Stdin:       true,
		Stdout:      true,
		StderrLimit: stderrBufferLimit,
		Sandbox:     sandbox,
	})
	if err != nil {
		return nil, fmt.Errorf("mcp stdio: %w", err)
	}
	return &StdioTransport{proc: p}, nil
}

// ChildDiagnostic returns a human-readable summary of the child's observed
// state for error wrappers — captured stderr (with a truncation marker if the
// ring overflowed) plus exit status once reaped, or "child still running" while
// alive. The running note is meaningful: it distinguishes "child died" from
// "child alive but stdout closed" in the classic initialize-EOF failure, e.g.:
//
//	mcp: initialize failed: EOF (child exit status 127; stderr:
//	  "Error: Cannot find module 'mcp-server-foo'")
//
// Operators can act on that without re-running anything.
func (t *StdioTransport) ChildDiagnostic() string {
	diag := t.proc.Diagnostic()
	if t.proc.Exited() {
		return diag
	}
	if diag == "" {
		return "child still running"
	}
	return "child still running; " + diag
}

func (t *StdioTransport) Send(_ context.Context, msg json.RawMessage) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	line := append(msg, '\n')
	_, err := t.proc.Stdin().Write(line)
	return err
}

func (t *StdioTransport) Receive(_ context.Context) (json.RawMessage, error) {
	line, err := t.proc.Stdout().ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	return json.RawMessage(line), nil
}

// Close kills the child and blocks until it is reaped and its stderr fully
// drained, so a subsequent ChildDiagnostic() is complete.
func (t *StdioTransport) Close() error {
	return t.proc.Close()
}

func newConnection(name string, transport Transport) *Connection {
	conn := &Connection{
		Name:      name,
		transport: transport,
		pending:   make(map[int64]chan callResult),
	}
	conn.recvCtx, conn.recvCancel = context.WithCancel(context.Background())
	return conn
}

// ConnectStdio connects to an MCP server via subprocess stdio.
//
// v1.0.6: the initialize / list-tools error paths now include the
// child's captured stderr and exit state via
// transport.ChildDiagnostic(). Pre-v1.0.6 these failures returned
// only "initialize failed: EOF" (or similar) which forced operators
// to re-run the child manually under strace / dtruss to see what
// actually went wrong. With the diagnostic appended, a missing
// dependency or version mismatch is visible in the original error.
func ConnectStdio(ctx context.Context, name, command string, args []string, env map[string]string, passthrough []string, sandbox func(*exec.Cmd)) (*Connection, error) {
	transport, err := NewStdioTransport(command, args, env, passthrough, sandbox)
	if err != nil {
		return nil, err
	}

	conn := newConnection(name, transport)

	// Initialize: send "initialize" request. On failure, give the
	// child a brief moment to flush any final stderr (collectStderr
	// runs in a goroutine; without this pause we sometimes report
	// EOF before the child's death-throes stderr has been read).
	// Then surface child-diagnostic alongside the raw error.
	if err := conn.initialize(ctx); err != nil {
		// Close() blocks until the child is reaped and its stderr drained,
		// so ChildDiagnostic() below is complete — no timing heuristic.
		_ = transport.Close()
		if diag := transport.ChildDiagnostic(); diag != "" {
			return nil, fmt.Errorf("mcp: initialize failed: %w (%s)", err, diag)
		}
		return nil, fmt.Errorf("mcp: initialize failed: %w", err)
	}

	// List tools.
	if err := conn.listTools(ctx); err != nil {
		_ = transport.Close()
		if diag := transport.ChildDiagnostic(); diag != "" {
			return nil, fmt.Errorf("mcp: list tools failed: %w (%s)", err, diag)
		}
		return nil, fmt.Errorf("mcp: list tools failed: %w", err)
	}

	return conn, nil
}

var nextID atomic.Int64

func (c *Connection) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := nextID.Add(1)
	req := jsonRPCRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	if err := c.receiverErr(); err != nil {
		return nil, err
	}

	done := c.registerPending(id)
	defer c.unregisterPending(id, done)

	c.startReceiver()
	if err := c.receiverErr(); err != nil {
		return nil, err
	}
	if err := c.transport.Send(ctx, data); err != nil {
		return nil, err
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-done:
		return res.result, res.err
	}
}

func (c *Connection) initialize(ctx context.Context) error {
	result, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": DefaultMCPProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]string{
			"name":    "roboticus",
			"version": version.Version,
		},
	})
	if err != nil {
		return err
	}

	var info struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if json.Unmarshal(result, &info) == nil {
		c.ServerName = info.ServerInfo.Name
		c.ServerVersion = info.ServerInfo.Version
		c.ProtocolVersion = info.ProtocolVersion
		if c.ProtocolVersion == "" {
			c.ProtocolVersion = DefaultMCPProtocolVersion
		}
		if setter, ok := c.transport.(protocolVersionSetter); ok {
			setter.setProtocolVersion(c.ProtocolVersion)
		}
	}

	// Send initialized notification (no id — MCP spec requirement).
	notif := jsonRPCNotification{JSONRPC: "2.0", Method: "notifications/initialized"}
	data, _ := json.Marshal(notif)
	_ = c.transport.Send(ctx, data)

	return nil
}

func (c *Connection) listTools(ctx context.Context) error {
	result, err := c.call(ctx, "tools/list", nil)
	if err != nil {
		return err
	}

	var resp struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Annotations *struct {
				ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
				DestructiveHint *bool `json:"destructiveHint,omitempty"`
			} `json:"annotations,omitempty"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return err
	}

	tools := make([]ToolDescriptor, len(resp.Tools))
	for i, t := range resp.Tools {
		td := ToolDescriptor{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema,
		}
		if t.Annotations != nil {
			td.ReadOnlyHint = t.Annotations.ReadOnlyHint
			td.DestructiveHint = t.Annotations.DestructiveHint
		}
		tools[i] = td
	}
	c.Tools = FilterByAllowlist(tools, c.allowlist)
	return nil
}

// applyAllowlist limits the connection to the server's tool_allowlist. It filters the tools
// already listed, and every later refresh and call honours it. It returns how many listed
// tools it hid.
func (c *Connection) applyAllowlist(allowlist []string) int {
	c.allowlist = append([]string(nil), allowlist...)
	listed := len(c.Tools)
	c.Tools = FilterByAllowlist(c.Tools, c.allowlist)
	return listed - len(c.Tools)
}

// RefreshTools re-discovers tools from the connected MCP server.
func (c *Connection) RefreshTools(ctx context.Context) error {
	return c.listTools(ctx)
}

// CallTool invokes a tool on the connected MCP server.
func (c *Connection) CallTool(ctx context.Context, name string, input json.RawMessage) (*ToolCallResult, error) {
	if len(c.allowlist) > 0 && !slices.Contains(c.allowlist, name) {
		return nil, fmt.Errorf("mcp: tool %q is not in the tool_allowlist of server %q", name, c.Name)
	}
	result, err := c.call(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": input,
	})
	if err != nil {
		return nil, err
	}

	return parseToolCallResult(result), nil
}

// Close terminates the connection.
func (c *Connection) Close() error {
	var err error
	c.closeOnce.Do(func() {
		if c.recvCancel != nil {
			c.recvCancel()
		}
		c.failAllPending(fmt.Errorf("mcp: connection closed"))
		c.setReceiverErr(fmt.Errorf("mcp: connection closed"))
		if c.transport != nil {
			err = c.transport.Close()
		}
	})
	return err
}

func (c *Connection) startReceiver() {
	c.receiverOnce.Do(func() {
		if c.recvCtx == nil || c.recvCancel == nil {
			c.recvCtx, c.recvCancel = context.WithCancel(context.Background())
		}
		go c.receiveLoop()
	})
}

func (c *Connection) registerPending(id int64) chan callResult {
	ch := make(chan callResult, 1)
	c.pendingMu.Lock()
	if c.pending == nil {
		c.pending = make(map[int64]chan callResult)
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()
	return ch
}

func (c *Connection) unregisterPending(id int64, ch chan callResult) {
	c.pendingMu.Lock()
	if current, ok := c.pending[id]; ok && current == ch {
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
}

func (c *Connection) takePending(id int64) chan callResult {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	ch := c.pending[id]
	delete(c.pending, id)
	return ch
}

func (c *Connection) failAllPending(err error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- callResult{err: err}
	}
}

func (c *Connection) setReceiverErr(err error) {
	if err == nil {
		return
	}
	c.recvErrMu.Lock()
	if c.recvErr == nil {
		c.recvErr = err
	}
	c.recvErrMu.Unlock()
}

func (c *Connection) receiverErr() error {
	c.recvErrMu.RLock()
	defer c.recvErrMu.RUnlock()
	return c.recvErr
}

func (c *Connection) receiveLoop() {
	for {
		respData, err := c.transport.Receive(c.recvCtx)
		if err != nil {
			if c.recvCtx.Err() != nil {
				return
			}
			c.setReceiverErr(err)
			c.failAllPending(err)
			if c.onDisconnect != nil {
				go c.onDisconnect(err)
			}
			return
		}

		if !responseHasID(respData) {
			c.handleNotification(respData)
			continue
		}

		var resp jsonRPCResponse
		if err := json.Unmarshal(respData, &resp); err != nil {
			err = fmt.Errorf("mcp: invalid response: %w", err)
			c.setReceiverErr(err)
			c.failAllPending(err)
			return
		}

		done := c.takePending(resp.ID)
		if done == nil {
			continue
		}
		if resp.Error != nil {
			done <- callResult{err: fmt.Errorf("mcp rpc error %d: %s", resp.Error.Code, resp.Error.Message)}
			continue
		}
		done <- callResult{result: resp.Result}
	}
}

func responseHasID(respData json.RawMessage) bool {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(respData, &raw); err != nil {
		return true
	}
	_, ok := raw["id"]
	return ok
}
