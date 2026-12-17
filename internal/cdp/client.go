package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// AntiDetectionArgs returns standard Chromium flags that disable automated flags
// and prevent anti-bot detection without triggering debugger anomalies.
func AntiDetectionArgs() []string {
	return []string{
		"--disable-blink-features=AutomationControlled",
		"--no-first-run",
		"--no-default-browser-check",
		"--remote-allow-origins=*",
		"--disable-background-networking",
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-features=IsolateOrigins,site-per-process,ProfilePickerOnStartup",
		"--no-sandbox",
	}
}

// BrowserVersion holds version metadata returned by CDP Browser.getVersion.
type BrowserVersion struct {
	ProtocolVersion string `json:"protocolVersion"`
	Product         string `json:"product"`
	Revision        string `json:"revision"`
	UserAgent       string `json:"userAgent"`
	JSVersion       string `json:"jsVersion"`
}

// GetBrowserVersion queries Chromium's real product and User-Agent metadata via Browser.getVersion.
func (c *Client) GetBrowserVersion(ctx context.Context) (BrowserVersion, error) {
	var ver BrowserVersion
	if err := c.Call(ctx, "Browser.getVersion", nil, &ver); err != nil {
		return BrowserVersion{}, err
	}
	return ver, nil
}

// TargetInfo describes a Chromium browser target (tab/page).
type TargetInfo struct {
	Description          string `json:"description"`
	DevtoolsFrontendURL  string `json:"devtoolsFrontendUrl"`
	ID                   string `json:"id"`
	Title                string `json:"title"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// cdpRequest is a JSON-RPC 2.0 message sent to Chromium.
type cdpRequest struct {
	ID     int64       `json:"id"`
	Method string      `json:"method"`
	Params interface{} `json:"params,omitempty"`
}

// cdpResponse is a JSON-RPC 2.0 response from Chromium.
type cdpResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cdpError       `json:"error,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

type cdpError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *cdpError) Error() string {
	return fmt.Sprintf("CDP error %d: %s (data: %s)", e.Code, e.Message, e.Data)
}

// Client represents a direct WebSocket client to a Chrome page target.
// It adheres to Zero-Runtime.enable: it NEVER calls Runtime.enable,
// completely avoiding the detection artifacts documented in anti-bot research.
type Client struct {
	wsURL   string
	conn    *websocket.Conn
	mu      sync.Mutex
	idSeq   int64
	pending map[int64]chan *cdpResponse
	events  map[string][]chan json.RawMessage
	done    chan struct{}
}

// Dial creates a new CDP WebSocket client.
func Dial(ctx context.Context, wsURL string) (*Client, error) {
	d := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	conn, _, err := d.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("dial cdp websocket: %w", err)
	}

	c := &Client{
		wsURL:   wsURL,
		conn:    conn,
		pending: make(map[int64]chan *cdpResponse),
		events:  make(map[string][]chan json.RawMessage),
		done:    make(chan struct{}),
	}

	go c.readPump()
	return c, nil
}

func (c *Client) readPump() {
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.closeLocked()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
	}()

	for {
		select {
		case <-c.done:
			return
		default:
			var resp cdpResponse
			if err := c.conn.ReadJSON(&resp); err != nil {
				return
			}

			if resp.ID != 0 {
				c.mu.Lock()
				ch, ok := c.pending[resp.ID]
				if ok {
					ch <- &resp
					delete(c.pending, resp.ID)
				}
				c.mu.Unlock()
			} else if resp.Method != "" {
				c.mu.Lock()
				handlers := c.events[resp.Method]
				for _, h := range handlers {
					select {
					case h <- resp.Params:
					default:
					}
				}
				c.mu.Unlock()
			}
		}
	}
}

// Call sends a CDP command and awaits its result.
// Security gate: explicitly rejects any attempt to invoke "Runtime.enable".
func (c *Client) Call(ctx context.Context, method string, params interface{}, result interface{}) error {
	if method == "Runtime.enable" {
		return errors.New("security policy violation: Runtime.enable is forbidden to prevent bot detection leaks")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	id := atomic.AddInt64(&c.idSeq, 1)
	req := cdpRequest{
		ID:     id,
		Method: method,
		Params: params,
	}

	respChan := make(chan *cdpResponse, 1)

	c.mu.Lock()
	if c.conn == nil {
		c.mu.Unlock()
		return errors.New("cdp client is not connected")
	}
	select {
	case <-c.done:
		c.mu.Unlock()
		return errors.New("cdp client is not connected")
	default:
	}
	c.pending[id] = respChan
	deadline, _ := ctx.Deadline()
	_ = c.conn.SetWriteDeadline(deadline)
	err := c.conn.WriteJSON(req)
	c.mu.Unlock()

	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("write cdp request %s: %w", method, err)
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case resp, ok := <-respChan:
		if !ok || resp == nil {
			return errors.New("cdp connection closed while awaiting response")
		}
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, result)
		}
		return nil
	}
}

// Close closes the WebSocket connection.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

// Done is closed when the connection is closed or the remote target disconnects.
func (c *Client) Done() <-chan struct{} { return c.done }

// Subscribe registers a buffered channel to receive CDP events for method.
// Call the returned unsubscribe function to remove the listener.
func (c *Client) Subscribe(method string) (<-chan json.RawMessage, func()) {
	ch := make(chan json.RawMessage, 16)
	c.mu.Lock()
	if c.events == nil {
		c.events = make(map[string][]chan json.RawMessage)
	}
	c.events[method] = append(c.events[method], ch)
	c.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			c.mu.Lock()
			list := c.events[method]
			for i, item := range list {
				if item == ch {
					c.events[method] = append(list[:i], list[i+1:]...)
					break
				}
			}
			c.mu.Unlock()
		})
	}
	return ch, unsub
}

func (c *Client) closeLocked() error {
	if c.conn == nil {
		return nil
	}
	select {
	case <-c.done:
		return nil
	default:
		close(c.done)
	}
	return c.conn.Close()
}

// DiscoverTargets lists active targets via http://<host>:<port>/json/list.
func DiscoverTargets(ctx context.Context, debugURL string) ([]TargetInfo, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", debugURL+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var targets []TargetInfo
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, err
	}
	return targets, nil
}
