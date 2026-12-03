package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

// Cookie represents a browser cookie transferred via CDP Network.getCookies/setCookies.
type Cookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain,omitempty"`
	Path     string  `json:"path,omitempty"`
	Secure   bool    `json:"secure,omitempty"`
	HTTPOnly bool    `json:"httpOnly,omitempty"`
	SameSite string  `json:"sameSite,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
	URL      string  `json:"url,omitempty"`
}

type rpcRequest struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcInbound struct {
	ID        *int64          `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *rpcError       `json:"error,omitempty"`
}

type eventSubscriber struct {
	id int64
	fn func(sessionID string, params json.RawMessage)
}

// Session manages multiplexed CDP JSON-RPC 2.0 over a raw WebSocket without enabling Runtime.enable.
type Session struct {
	ws     *WSConn
	nextID atomic.Int64
	subSeq atomic.Int64

	mu        sync.Mutex
	pending   map[int64]chan rpcInbound
	events    map[string][]eventSubscriber
	sessionID string
	closed    bool
	closeErr  error
	done      chan struct{}
}

// DialSession opens a CDP JSON-RPC Session on wsURL.
func DialSession(ctx context.Context, wsURL string) (*Session, error) {
	ws, err := DialWS(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	s := &Session{
		ws:      ws,
		pending: make(map[int64]chan rpcInbound),
		events:  make(map[string][]eventSubscriber),
		done:    make(chan struct{}),
	}
	go s.readLoop()
	return s, nil
}

func (s *Session) readLoop() {
	defer close(s.done)
	for {
		raw, err := s.ws.ReadMessage()
		if err != nil {
			s.failPending(err)
			return
		}
		var msg rpcInbound
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.ID != nil {
			s.mu.Lock()
			ch := s.pending[*msg.ID]
			delete(s.pending, *msg.ID)
			s.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}
		if msg.Method != "" {
			s.mu.Lock()
			subs := append([]eventSubscriber(nil), s.events[msg.Method]...)
			s.mu.Unlock()
			for _, sub := range subs {
				sub.fn(msg.SessionID, msg.Params)
			}
		}
	}
}

func (s *Session) failPending(err error) {
	s.mu.Lock()
	s.closed = true
	s.closeErr = err
	for id, ch := range s.pending {
		close(ch)
		delete(s.pending, id)
	}
	s.mu.Unlock()
}

// Close closes the CDP WebSocket connection.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	err := s.ws.Close()
	<-s.done
	return err
}

// Done is closed when the underlying WebSocket read loop terminates.
func (s *Session) Done() <-chan struct{} {
	return s.done
}

// OnEvent registers an event callback for a CDP method (e.g. "Runtime.bindingCalled").
func (s *Session) OnEvent(method string, fn func(sessionID string, params json.RawMessage)) func() {
	subID := s.subSeq.Add(1)
	s.mu.Lock()
	s.events[method] = append(s.events[method], eventSubscriber{id: subID, fn: fn})
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		list := s.events[method]
		for i, item := range list {
			if item.id == subID {
				s.events[method] = append(list[:i], list[i+1:]...)
				break
			}
		}
	}
}

// Call executes a CDP command and unmarshals result into out if non-nil.
func (s *Session) Call(ctx context.Context, method string, params any, out any) error {
	return s.CallSession(ctx, s.sessionID, method, params, out)
}

// CallSession executes a CDP command targeting a specific flattened sessionId.
func (s *Session) CallSession(ctx context.Context, sessionID, method string, params any, out any) error {
	id := s.nextID.Add(1)
	ch := make(chan rpcInbound, 1)

	s.mu.Lock()
	if s.closed {
		err := s.closeErr
		if err == nil {
			err = errors.New("CDP session closed")
		}
		s.mu.Unlock()
		return err
	}
	s.pending[id] = ch
	s.mu.Unlock()

	payload, err := json.Marshal(rpcRequest{
		ID:        id,
		Method:    method,
		Params:    params,
		SessionID: sessionID,
	})
	if err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return err
	}

	if err := s.ws.WriteText(payload); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return err
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return errors.New("CDP session closed while awaiting response")
		}
		if msg.Error != nil {
			return fmt.Errorf("CDP %s error %d: %s", method, msg.Error.Code, msg.Error.Message)
		}
		if out != nil && len(msg.Result) > 0 {
			if err := json.Unmarshal(msg.Result, out); err != nil {
				return fmt.Errorf("unmarshal CDP %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return ctx.Err()
	}
}

// SetDefaultSession sets the flattened target sessionId used by convenience methods.
func (s *Session) SetDefaultSession(sessionID string) {
	s.mu.Lock()
	s.sessionID = sessionID
	s.mu.Unlock()
}

// CreatePage opens a new page target and attaches to it (never calling Runtime.enable!).
func (s *Session) CreatePage(ctx context.Context, targetURL string) (targetID, attachSessionID string, err error) {
	if targetURL == "" {
		targetURL = "about:blank"
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := s.CallSession(ctx, "", "Target.createTarget", map[string]any{"url": targetURL}, &created); err != nil {
		return "", "", err
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := s.CallSession(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": created.TargetID,
		"flatten":  true,
	}, &attached); err != nil {
		return created.TargetID, "", err
	}
	_ = s.CallSession(ctx, attached.SessionID, "Page.enable", nil, nil)
	return created.TargetID, attached.SessionID, nil
}

// AttachFirstPage finds an existing "page" target (or creates one) and attaches without Runtime.enable.
func (s *Session) AttachFirstPage(ctx context.Context) (targetID, attachSessionID string, err error) {
	return s.AttachPageMatching(ctx, "")
}

// AttachPageMatching attaches to a "page" target whose URL contains urlSubstr (if non-empty),
// or falls back to the first available page target (or creates one).
func (s *Session) AttachPageMatching(ctx context.Context, urlSubstr string) (targetID, attachSessionID string, err error) {
	var targets struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			URL      string `json:"url"`
		} `json:"targetInfos"`
	}
	if err := s.CallSession(ctx, "", "Target.getTargets", nil, &targets); err == nil {
		var firstMatch string
		want := strings.ToLower(strings.TrimSpace(urlSubstr))
		for _, info := range targets.TargetInfos {
			if info.Type != "page" {
				continue
			}
			if firstMatch == "" {
				firstMatch = info.TargetID
			}
			if want != "" && strings.Contains(strings.ToLower(info.URL), want) {
				var attached struct {
					SessionID string `json:"sessionId"`
				}
				if err := s.CallSession(ctx, "", "Target.attachToTarget", map[string]any{
					"targetId": info.TargetID,
					"flatten":  true,
				}, &attached); err == nil {
					_ = s.CallSession(ctx, attached.SessionID, "Page.enable", nil, nil)
					return info.TargetID, attached.SessionID, nil
				}
			}
		}
		if firstMatch != "" {
			var attached struct {
				SessionID string `json:"sessionId"`
			}
			if err := s.CallSession(ctx, "", "Target.attachToTarget", map[string]any{
				"targetId": firstMatch,
				"flatten":  true,
			}, &attached); err == nil {
				_ = s.CallSession(ctx, attached.SessionID, "Page.enable", nil, nil)
				return firstMatch, attached.SessionID, nil
			}
		}
	}
	return s.CreatePage(ctx, "about:blank")
}

// Navigate navigates the active page target via Page.navigate.
func (s *Session) Navigate(ctx context.Context, pageURL string) error {
	var res struct {
		ErrorText string `json:"errorText"`
	}
	if err := s.Call(ctx, "Page.navigate", map[string]any{"url": pageURL}, &res); err != nil {
		return err
	}
	if res.ErrorText != "" {
		return fmt.Errorf("navigation failed: %s", res.ErrorText)
	}
	return nil
}

// Evaluate runs JavaScript via Runtime.evaluate without ever calling Runtime.enable.
func (s *Session) Evaluate(ctx context.Context, expr string, awaitPromise bool, out any) error {
	var res struct {
		Result struct {
			Type        string          `json:"type"`
			Subtype     string          `json:"subtype"`
			Value       json.RawMessage `json:"value"`
			Description string          `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := s.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  awaitPromise,
	}, &res); err != nil {
		return err
	}
	if res.ExceptionDetails != nil {
		msg := res.ExceptionDetails.Text
		if res.ExceptionDetails.Exception != nil && res.ExceptionDetails.Exception.Description != "" {
			msg = res.ExceptionDetails.Exception.Description
		}
		return fmt.Errorf("JS exception: %s", msg)
	}
	if out != nil && len(res.Result.Value) > 0 && string(res.Result.Value) != "undefined" {
		if err := json.Unmarshal(res.Result.Value, out); err != nil {
			return fmt.Errorf("decode evaluate value: %w", err)
		}
	}
	return nil
}

// AddScriptOnNewDocument registers a persistent Page.addScriptToEvaluateOnNewDocument script.
func (s *Session) AddScriptOnNewDocument(ctx context.Context, source string) error {
	return s.Call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": source}, nil)
}

// AddBinding exposes a host callback named name to JS via Runtime.addBinding and Runtime.bindingCalled.
func (s *Session) AddBinding(ctx context.Context, name string, onCall func(payload string)) (func(), error) {
	unsub := s.OnEvent("Runtime.bindingCalled", func(_ string, params json.RawMessage) {
		var evt struct {
			Name    string `json:"name"`
			Payload string `json:"payload"`
		}
		if err := json.Unmarshal(params, &evt); err == nil && evt.Name == name {
			onCall(evt.Payload)
		}
	})
	if err := s.Call(ctx, "Runtime.addBinding", map[string]any{"name": name}, nil); err != nil {
		unsub()
		return nil, err
	}
	return unsub, nil
}

// GetCookies retrieves browser cookies via Network.getCookies.
func (s *Session) GetCookies(ctx context.Context, urls []string) ([]Cookie, error) {
	params := map[string]any{}
	if len(urls) > 0 {
		params["urls"] = urls
	}
	var res struct {
		Cookies []Cookie `json:"cookies"`
	}
	if err := s.Call(ctx, "Network.getCookies", params, &res); err != nil {
		return nil, err
	}
	return res.Cookies, nil
}

// SetCookies injects cookies via Network.setCookies.
func (s *Session) SetCookies(ctx context.Context, cookies []Cookie) error {
	if len(cookies) == 0 {
		return nil
	}
	return s.Call(ctx, "Network.setCookies", map[string]any{"cookies": cookies}, nil)
}

// ClearBrowserCookies clears all browser cookies via Network.clearBrowserCookies.
func (s *Session) ClearBrowserCookies(ctx context.Context) error {
	return s.Call(ctx, "Network.clearBrowserCookies", nil, nil)
}

// InsertText sends multiline-safe text directly to the focused DOM node via Input.insertText.
func (s *Session) InsertText(ctx context.Context, text string) error {
	return s.Call(ctx, "Input.insertText", map[string]any{"text": text}, nil)
}

// DispatchKey dispatches keyDown + keyUp events via Input.dispatchKeyEvent.
func (s *Session) DispatchKey(ctx context.Context, key, code string, keyCode, modifiers int) error {
	base := map[string]any{
		"key":                   key,
		"code":                  code,
		"windowsVirtualKeyCode": keyCode,
		"nativeVirtualKeyCode":  keyCode,
		"modifiers":             modifiers,
	}
	down := map[string]any{"type": "rawKeyDown"}
	for k, v := range base {
		down[k] = v
	}
	if err := s.Call(ctx, "Input.dispatchKeyEvent", down, nil); err != nil {
		return err
	}
	up := map[string]any{"type": "keyUp"}
	for k, v := range base {
		up[k] = v
	}
	return s.Call(ctx, "Input.dispatchKeyEvent", up, nil)
}

// ClickPoint clicks viewport coordinates (x, y) via Input.dispatchMouseEvent.
func (s *Session) ClickPoint(ctx context.Context, x, y float64) error {
	for _, typ := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		params := map[string]any{
			"type":       typ,
			"x":          x,
			"y":          y,
			"button":     "left",
			"clickCount": 1,
		}
		if typ == "mouseMoved" {
			delete(params, "button")
			delete(params, "clickCount")
		}
		if err := s.Call(ctx, "Input.dispatchMouseEvent", params, nil); err != nil {
			return err
		}
	}
	return nil
}
