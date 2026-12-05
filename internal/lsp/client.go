// Package lsp implements a minimal Language Server Protocol client used to
// provide hover, go-to-definition, and find-references in the review UI. It
// speaks just enough LSP (initialize, didOpen/didChange, hover, definition,
// references, shutdown) to drive language servers over stdio; it is not a
// general-purpose LSP library.
package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// requestTimeout bounds a single LSP request round-trip. The first hover on a
// large module can take several seconds while gopls loads packages.
const requestTimeout = 15 * time.Second

// ErrTimeout marks a request the server did not answer within the client's
// timeout. A cold gopls can take 20-30s on references to a widely imported
// identifier while it type-checks the importers, so callers report it as
// "try again" rather than as a broken server.
var ErrTimeout = errors.New("timed out")

// progressGrace bounds the wait for a server to report ANY startup work
// after initialize. typescript-language-server begins its within ~100ms;
// a server that says nothing in this window is treated as ready.
const progressGrace = time.Second

// jsonrpcMessage is one incoming JSON-RPC 2.0 message. A message with both
// Method and ID is a server->client request; Method without ID is a
// notification; ID without Method is a response to one of our requests.
type jsonrpcMessage struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *ResponseError   `json:"error,omitempty"`

	// raw is the frame body as received, kept for debug logging only.
	raw []byte
}

// ResponseError is a JSON-RPC error object.
type ResponseError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *ResponseError) Error() string { return fmt.Sprintf("lsp: %s (code %d)", e.Message, e.Code) }

// Client is a JSON-RPC 2.0 client over a stdio-style transport.
type Client struct {
	// name and debug only feed debug logging.
	name  string
	debug bool

	stdin   io.WriteCloser
	writeMu sync.Mutex // serializes frame writes to stdin

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan jsonrpcMessage

	// done is closed when the transport dies. readLoop exit and Close race
	// to close it, hence doneOnce.
	done     chan struct{}
	doneOnce sync.Once

	// progressMu guards the $/progress bookkeeping read by WaitReady.
	progressMu     sync.Mutex
	progressActive map[string]bool
	progressSeen   bool
	// status is the last experimental/serverStatus (rust-analyzer), nil
	// until one arrives.
	status *serverStatus
	// expectStatus declares serverStatus in Initialize and makes WaitReady
	// wait for the first one (Language.ServerStatus), for its grace period.
	// Set before Initialize; cleared by stopExpectingStatus.
	expectStatus bool

	// settings answers the server's workspace/configuration pulls, keyed by
	// section name.
	settings map[string]any

	provides providers

	// kill is nil for in-memory pipe transports (tests).
	kill func()

	// timeout bounds each call; requestTimeout outside tests.
	timeout time.Duration
}

// newClient wraps an LSP server reachable via the given pipes and starts the
// reader loop. kill, when non-nil, force-terminates the server process after
// Close's polite shutdown handshake. A non-empty settings also makes
// Initialize declare workspace/configuration: a server only pulls
// configuration from a client that says it can be asked.
func newClient(name string, stdin io.WriteCloser, stdout io.Reader, kill func(), settings map[string]any) *Client {
	c := &Client{
		name:           name,
		debug:          debugEnabled(),
		stdin:          stdin,
		pending:        make(map[int64]chan jsonrpcMessage),
		done:           make(chan struct{}),
		progressActive: make(map[string]bool),
		settings:       settings,
		kill:           kill,
		timeout:        requestTimeout,
	}
	go c.readLoop(stdout)
	return c
}

func (c *Client) debugf(format string, args ...any) {
	debugf(c.debug, c.name, format, args...)
}

// Dead reports whether the transport has closed (server exited or crashed).
func (c *Client) Dead() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *Client) readLoop(stdout io.Reader) {
	defer c.markDone()
	r := bufio.NewReader(stdout)
	for {
		msg, err := readFrame(r)
		if err != nil {
			c.debugf("reader stopped: %v", err)
			return
		}
		if c.debug {
			c.debugf("<- %s", truncateForLog(msg.raw))
		}
		c.dispatch(msg)
	}
}

func (c *Client) markDone() {
	c.doneOnce.Do(func() { close(c.done) })
	c.mu.Lock()
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
}

const maxFrameBytes = 64 << 20

func readFrame(r *bufio.Reader) (jsonrpcMessage, error) {
	var msg jsonrpcMessage
	contentLen := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return msg, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break // end of headers
		}
		if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
			if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &contentLen); err != nil {
				return msg, fmt.Errorf("lsp: bad Content-Length %q: %w", v, err)
			}
		}
	}
	if contentLen < 0 {
		return msg, fmt.Errorf("lsp: missing Content-Length header")
	}
	if contentLen > maxFrameBytes {
		return msg, fmt.Errorf("lsp: frame of %d bytes exceeds the %d-byte limit", contentLen, maxFrameBytes)
	}
	body := make([]byte, contentLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return msg, err
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return msg, fmt.Errorf("lsp: parsing message: %w", err)
	}
	msg.raw = body
	return msg, nil
}

func (c *Client) dispatch(msg jsonrpcMessage) {
	if msg.Method != "" {
		if msg.ID != nil {
			c.respondToServerRequest(msg)
		}
		switch msg.Method {
		case "$/progress":
			c.trackProgress(msg.Params)
		case "experimental/serverStatus":
			c.trackStatus(msg.Params)
		}
		// Other notifications (window/showMessage, publishDiagnostics, ...)
		// are intentionally ignored.
		return
	}
	if msg.ID == nil {
		return
	}
	var id int64
	if err := json.Unmarshal(*msg.ID, &id); err != nil {
		return
	}
	c.mu.Lock()
	ch, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if ok {
		ch <- msg
	}
}

// trackProgress compares tokens as raw JSON: LSP allows a string or a number,
// and either one round-trips identically between the begin and its end.
func (c *Client) trackProgress(params json.RawMessage) {
	var p struct {
		Token json.RawMessage `json:"token"`
		Value struct {
			Kind string `json:"kind"`
		} `json:"value"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	token := string(p.Token)
	c.progressMu.Lock()
	defer c.progressMu.Unlock()
	switch p.Value.Kind {
	case "begin":
		c.progressSeen = true
		c.progressActive[token] = true
	case "end":
		delete(c.progressActive, token)
	}
}

// serverStatus is rust-analyzer's experimental/serverStatus. Its phases
// (cargo metadata, crate graph, sysroot scan) are separate progress tokens
// with gaps between them, so no progress may be active while the workspace
// is still unloaded; quiescent is the one signal that spans them all.
type serverStatus struct {
	Quiescent bool `json:"quiescent"`
}

func (c *Client) trackStatus(params json.RawMessage) {
	var st serverStatus
	if err := json.Unmarshal(params, &st); err != nil {
		return
	}
	c.progressMu.Lock()
	defer c.progressMu.Unlock()
	c.status = &st
}

func (c *Client) progressState() (seen, busy bool) {
	c.progressMu.Lock()
	defer c.progressMu.Unlock()
	if c.status != nil {
		return true, !c.status.Quiescent
	}
	if c.expectStatus {
		// Progress before the first status may end between two phases.
		return false, true
	}
	return c.progressSeen, len(c.progressActive) > 0
}

// stopExpectingStatus gives up on serverStatus when none came within the
// grace period (a rust-analyzer behind a proxy that drops experimental
// notifications), so this wait and the later ones go by progress alone.
// It reports whether the client was still waiting for one.
func (c *Client) stopExpectingStatus() bool {
	c.progressMu.Lock()
	defer c.progressMu.Unlock()
	if !c.expectStatus || c.status != nil {
		return false
	}
	c.expectStatus = false
	return true
}

// WaitReady blocks until the server has finished the startup work it reports
// through work-done progress, or until one of the budgets runs out.
//
// This is not an optimization — it is what makes the first answer correct.
// typescript-language-server serves requests while it is still building the
// project, and serves them WRONG: a definition resolves to the import
// statement under the cursor instead of the imported symbol, and hovers come
// back bare. Nothing in those replies marks them as provisional, so unlike
// gopls's "no views" there is no error for withClient to retry on. Its
// "Initializing JS/TS language features" progress is the one signal that the
// answers have become trustworthy.
//
// grace bounds the wait for the server to report anything at all; timeout
// bounds the work itself. Overrunning either yields to the caller rather than
// failing: a slow answer beats none.
func (c *Client) WaitReady(grace, timeout time.Duration) {
	const tick = 25 * time.Millisecond
	start := time.Now()
	deadline := start.Add(grace)
	for {
		seen, _ := c.progressState()
		if seen {
			break
		}
		if c.Dead() || time.Now().After(deadline) {
			if c.stopExpectingStatus() {
				if seen, _ := c.progressState(); seen {
					c.debugf("wait-ready: no serverStatus within %s, waiting on progress", grace)
					break
				}
			}
			c.debugf("wait-ready: no progress reported within %s, treating as ready", grace)
			return
		}
		time.Sleep(tick)
	}
	deadline = time.Now().Add(timeout)
	for {
		if _, busy := c.progressState(); !busy {
			c.debugf("wait-ready: startup work finished after %s", roundDuration(time.Since(start)))
			return
		}
		if c.Dead() || time.Now().After(deadline) {
			c.debugf("wait-ready: gave up after %s (dead=%v), answering anyway", roundDuration(time.Since(start)), c.Dead())
			return
		}
		time.Sleep(tick)
	}
}

// respondToServerRequest answers every server->client request so a server
// never blocks waiting on us: workspace/configuration from settings, anything
// else with null.
func (c *Client) respondToServerRequest(msg jsonrpcMessage) {
	var result any
	if msg.Method == "workspace/configuration" {
		var params struct {
			Items []struct {
				Section string `json:"section"`
			} `json:"items"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		out := make([]any, len(params.Items))
		for i, item := range params.Items {
			out[i] = lookupSection(c.settings, item.Section)
		}
		result = out
	}
	resp := map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}
	_ = c.writeFrame(resp)
}

// lookupSection resolves a workspace/configuration section against settings:
// an exact key first, then a dotted path through nested maps ("python.analysis"
// finds settings["python"]["analysis"]). nil when there is no such section,
// which the server reads as "use your default".
func lookupSection(settings map[string]any, section string) any {
	if v, ok := settings[section]; ok {
		return v
	}
	var cur any = settings
	for part := range strings.SplitSeq(section, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		if cur, ok = m[part]; !ok {
			return nil
		}
	}
	return cur
}

func (c *Client) writeFrame(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if c.debug {
		c.debugf("-> %s", truncateForLog(body))
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := fmt.Fprintf(c.stdin, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err = c.stdin.Write(body)
	return err
}

func (c *Client) call(method string, params any, out any) (err error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan jsonrpcMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	if c.debug {
		// The frame lines carry the payloads; this one ties a request to its
		// method (responses only carry an id) and says how long it took.
		start := time.Now()
		defer func() {
			outcome := "ok"
			if err != nil {
				outcome = "error: " + err.Error()
			}
			c.debugf("%s #%d finished in %s: %s", method, id, roundDuration(time.Since(start)), outcome)
		}()
	}

	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	if err := c.writeFrame(req); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("lsp: writing %s: %w", method, err)
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return fmt.Errorf("lsp: server exited during %s", method)
		}
		if msg.Error != nil {
			return msg.Error
		}
		if out == nil || len(msg.Result) == 0 || string(msg.Result) == "null" {
			return nil
		}
		return json.Unmarshal(msg.Result, out)
	case <-time.After(c.timeout):
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		// Without the cancel the server keeps working on an answer nobody
		// reads, competing with the requests that follow. gopls keeps the
		// type-checks it finished, so a retry still starts warmer.
		_ = c.notify("$/cancelRequest", map[string]any{"id": id})
		return fmt.Errorf("lsp: %s %w after %s", method, ErrTimeout, c.timeout)
	case <-c.done:
		return fmt.Errorf("lsp: server exited during %s", method)
	}
}

func (c *Client) notify(method string, params any) error {
	return c.writeFrame(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// Initialize performs the LSP initialize handshake for rootDir. initOpts, when
// non-nil, is sent as initializationOptions (see Language.InitOptions).
func (c *Client) Initialize(rootDir string, initOpts map[string]any) error {
	rootURI := PathToURI(rootDir)
	caps := map[string]any{
		// Opting in is what makes the server report its startup work at
		// all — WaitReady has nothing to wait on without this.
		"window": map[string]any{"workDoneProgress": true},
		"textDocument": map[string]any{
			"hover": map[string]any{
				"contentFormat": []string{"markdown", "plaintext"},
			},
			"definition": map[string]any{},
			"references": map[string]any{},
		},
	}
	if c.expectStatus {
		caps["experimental"] = map[string]any{"serverStatusNotification": true}
	}
	if len(c.settings) > 0 {
		caps["workspace"] = map[string]any{"configuration": true}
	}
	params := map[string]any{
		// nil, never crit's pid: a node server given a processId watches it
		// with kill(pid, 0), which the sandbox refuses, and exits a few
		// seconds after initialize with no message.
		"processId": nil,
		"rootUri":   rootURI,
		"workspaceFolders": []map[string]any{
			{"uri": rootURI, "name": filepath.Base(rootDir)},
		},
		"capabilities": caps,
	}
	if initOpts != nil {
		params["initializationOptions"] = initOpts
	}
	var result struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if err := c.call("initialize", params, &result); err != nil {
		return err
	}
	c.provides = providers{
		hover:      providerDeclared(result.Capabilities["hoverProvider"]),
		definition: providerDeclared(result.Capabilities["definitionProvider"]),
		references: providerDeclared(result.Capabilities["referencesProvider"]),
	}
	return c.notify("initialized", map[string]any{})
}

func providerDeclared(raw json.RawMessage) bool {
	switch s := strings.TrimSpace(string(raw)); s {
	case "", "null", "false":
		return false
	default:
		return true
	}
}

type providers struct{ hover, definition, references bool }

func (c *Client) provided(declared bool, method string) bool {
	if !declared {
		c.debugf("%s not provided by the server; answering empty", method)
	}
	return declared
}

// DidOpen tells the server a document is open with the given content.
func (c *Client) DidOpen(path, languageID, text string, version int) error {
	return c.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        PathToURI(path),
			"languageId": languageID,
			"version":    version,
			"text":       text,
		},
	})
}

// DidChange sends a full-content update for an open document.
func (c *Client) DidChange(path, text string, version int) error {
	return c.notify("textDocument/didChange", map[string]any{
		"textDocument": map[string]any{
			"uri":     PathToURI(path),
			"version": version,
		},
		"contentChanges": []map[string]any{{"text": text}},
	})
}

// DidClose tells the server a document is no longer open, so it reads the
// file from disk again.
func (c *Client) DidClose(path string) error {
	return c.notify("textDocument/didClose", map[string]any{
		"textDocument": map[string]any{"uri": PathToURI(path)},
	})
}

// Hover returns hover contents as markdown for a 0-based UTF-16 position, or
// "" when the server has nothing to show.
func (c *Client) Hover(path string, line, character int) (string, error) {
	if !c.provided(c.provides.hover, "hover") {
		return "", nil
	}
	var result struct {
		Contents json.RawMessage `json:"contents"`
	}
	if err := c.call("textDocument/hover", positionParams(path, line, character), &result); err != nil {
		return "", err
	}
	return hoverContentsToMarkdown(result.Contents), nil
}

// Location is a definition target. Line and Character are 0-based (UTF-16).
type Location struct {
	Path      string
	Line      int
	Character int
}

// Definition returns definition locations for a 0-based UTF-16 position.
func (c *Client) Definition(path string, line, character int) ([]Location, error) {
	if !c.provided(c.provides.definition, "definition") {
		return nil, nil
	}
	var raw json.RawMessage
	if err := c.call("textDocument/definition", positionParams(path, line, character), &raw); err != nil {
		return nil, err
	}
	return parseLocations(raw), nil
}

// References returns all reference locations (including the declaration).
func (c *Client) References(path string, line, character int) ([]Location, error) {
	if !c.provided(c.provides.references, "references") {
		return nil, nil
	}
	params := positionParams(path, line, character)
	params["context"] = map[string]any{"includeDeclaration": true}
	var raw json.RawMessage
	if err := c.call("textDocument/references", params, &raw); err != nil {
		return nil, err
	}
	return parseLocations(raw), nil
}

// Close performs the polite shutdown handshake, then force-terminates the
// server if it does not exit promptly.
func (c *Client) Close() {
	// Bound the handshake (call's own timeout is requestTimeout): Close runs
	// under the manager's locks.
	sdDone := make(chan struct{})
	go func() {
		_ = c.call("shutdown", nil, nil)
		_ = c.notify("exit", nil)
		close(sdDone)
	}()
	select {
	case <-sdDone:
	case <-time.After(2 * time.Second):
	}
	_ = c.stdin.Close()
	if c.kill != nil {
		c.kill()
	}
	c.markDone()
}

func positionParams(path string, line, character int) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{"uri": PathToURI(path)},
		"position":     map[string]any{"line": line, "character": character},
	}
}

// hoverContentsToMarkdown normalizes the LSP hover contents union
// (MarkupContent | MarkedString | MarkedString[]) into one markdown string.
func hoverContentsToMarkdown(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	// MarkupContent or MarkedString object form: {kind|language, value}
	var obj struct {
		Value    string `json:"value"`
		Language string `json:"language"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && obj.Value != "" {
		if obj.Language != "" {
			return "```" + obj.Language + "\n" + obj.Value + "\n```"
		}
		return obj.Value
	}
	// Bare string
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	// Array of MarkedString
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		parts := make([]string, 0, len(arr))
		for _, el := range arr {
			if part := hoverContentsToMarkdown(el); part != "" {
				parts = append(parts, part)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

// parseLocations normalizes Location | Location[] | LocationLink[] into a
// flat list.
func parseLocations(raw json.RawMessage) []Location {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	type lspRange struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	}
	type lspLocation struct {
		URI       string   `json:"uri"`
		Range     lspRange `json:"range"`
		TargetURI string   `json:"targetUri"`
		TargetSel lspRange `json:"targetSelectionRange"`
	}
	toLocation := func(l lspLocation) (Location, bool) {
		uri, rng := l.URI, l.Range
		if uri == "" {
			uri, rng = l.TargetURI, l.TargetSel
		}
		path := URIToPath(uri)
		if path == "" {
			return Location{}, false
		}
		return Location{Path: path, Line: rng.Start.Line, Character: rng.Start.Character}, true
	}
	var one lspLocation
	if err := json.Unmarshal(raw, &one); err == nil && (one.URI != "" || one.TargetURI != "") {
		if loc, ok := toLocation(one); ok {
			return []Location{loc}
		}
		return nil
	}
	var many []lspLocation
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil
	}
	locs := make([]Location, 0, len(many))
	for _, l := range many {
		if loc, ok := toLocation(l); ok {
			locs = append(locs, loc)
		}
	}
	return locs
}

// PathToURI converts an absolute filesystem path to a file:// URI.
func PathToURI(path string) string {
	path = filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(path, "/") {
		path = "/" + path // file:///C:/...
	}
	u := url.URL{Scheme: "file", Path: path}
	return u.String()
}

// URIToPath converts a file:// URI back to a filesystem path. Returns "" for
// non-file URIs.
func URIToPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	path := u.Path
	if runtime.GOOS == "windows" {
		path = strings.TrimPrefix(path, "/")
	}
	return filepath.FromSlash(path)
}
