package cdp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"webaifree.local/v2/internal/netproxy"
)

var reDevToolsWS = regexp.MustCompile(`DevTools listening on (ws://127\.0\.0\.1:\d+/devtools/browser/[^\s]+)`)

// BrowserCandidate describes a Chromium-compatible browser installed on the host OS.
type BrowserCandidate struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// LaunchOptions configures launching an isolated CDP browser process.
type LaunchOptions struct {
	ExecutablePath    string
	BrowserPreference string
	ProfileDir        string
	Headless          bool
	InitialURL        string
	WindowWidth       int
	WindowHeight      int
	DisableCoopProxy  bool
	Logf              func(format string, args ...any)
}

// BrowserProcess wraps a Chromium-family process started with an isolated profile and CDP WebSocket.
type BrowserProcess struct {
	Candidate BrowserCandidate
	Cmd       *exec.Cmd
	WSURL     string
	Session   *Session
	coopProxy *netproxy.CoopProxy
	jobHandle interface{ TerminateAndClose() }

	mu     sync.Mutex
	closed bool
	done   <-chan struct{}
}

// DiscoverBrowsers returns all Chromium-compatible browsers found on the system.
func DiscoverBrowsers() []BrowserCandidate {
	return platformBrowserCandidates()
}

// ResolveBrowser chooses the preferred Chromium browser, respecting the OS default first when pref=="auto".
func ResolveBrowser(preference string) (BrowserCandidate, string, error) {
	candidates := DiscoverBrowsers()
	defaultID := DetectDefaultBrowserID()
	if len(candidates) == 0 {
		return BrowserCandidate{}, defaultID, errors.New("no compatible Chromium browser (Brave, Chrome, Edge, Chromium) found on this system")
	}

	pref := strings.ToLower(strings.TrimSpace(preference))
	if pref != "" && pref != "auto" {
		for _, c := range candidates {
			if c.ID == pref {
				return c, defaultID, nil
			}
		}
		return BrowserCandidate{}, defaultID, fmt.Errorf("requested browser %q is not installed", pref)
	}

	if defaultID != "" {
		for _, c := range candidates {
			if c.ID == defaultID {
				return c, defaultID, nil
			}
		}
	}

	// Never silently jump straight to Edge first unless Edge is the only installed browser.
	for _, order := range []string{"brave", "chrome", "chromium", "chromium-gost", "yandex", "vivaldi", "edge"} {
		for _, c := range candidates {
			if c.ID == order {
				return c, defaultID, nil
			}
		}
	}
	return candidates[0], defaultID, nil
}

func cleanProfileLocks(profileDir string) {
	for _, name := range []string{"SingletonLock", "SingletonCookie", "SingletonSocket", "lockfile", "DevToolsActivePort"} {
		_ = os.Remove(filepath.Join(profileDir, name))
	}
}

func readDevToolsActivePort(profileDir string) string {
	raw, err := os.ReadFile(filepath.Join(profileDir, "DevToolsActivePort"))
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return ""
	}
	port := strings.TrimSpace(lines[0])
	path := strings.TrimSpace(lines[1])
	if port == "" || !strings.HasPrefix(path, "/devtools/browser/") {
		return ""
	}
	return "ws://127.0.0.1:" + port + path
}

func reserveFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func fetchDevToolsWSURL(ctx context.Context, port int) string {
	if port <= 0 {
		return ""
	}
	return fetchDevToolsWSURLFromBase(ctx, fmt.Sprintf("http://127.0.0.1:%d", port))
}

func fetchDevToolsWSURLFromBase(ctx context.Context, baseURL string) string {
	reqCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/json/version", nil)
	if err != nil {
		return ""
	}
	client := &http.Client{
		Timeout: 1 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return ""
	}
	var meta struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return ""
	}
	ws := strings.TrimSpace(meta.WebSocketDebuggerURL)
	if strings.HasPrefix(ws, "ws://127.0.0.1:") || strings.HasPrefix(ws, "ws://localhost:") {
		return ws
	}
	return ""
}

// LaunchBrowser launches an isolated browser instance and connects a stealth CDP Session.
func LaunchBrowser(ctx context.Context, opts LaunchOptions) (*BrowserProcess, error) {
	if opts.ProfileDir == "" {
		return nil, errors.New("ProfileDir is required for isolated browser launch")
	}

	var cand BrowserCandidate
	if opts.ExecutablePath != "" {
		cand = BrowserCandidate{ID: "custom", Name: filepath.Base(opts.ExecutablePath), Path: opts.ExecutablePath}
	} else {
		var err error
		cand, _, err = ResolveBrowser(opts.BrowserPreference)
		if err != nil {
			return nil, err
		}
	}

	effectiveProfileDir := opts.ProfileDir
	if cand.ID != "" && cand.ID != "custom" {
		effectiveProfileDir = filepath.Join(opts.ProfileDir, cand.ID)
	}
	if err := os.MkdirAll(effectiveProfileDir, 0700); err != nil {
		return nil, err
	}
	cleanProfileLocks(effectiveProfileDir)

	w, h := opts.WindowWidth, opts.WindowHeight
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 840
	}

	debugPort, portErr := reserveFreeLoopbackPort()
	if portErr != nil {
		debugPort = 0
	}

	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
	}
	if debugPort > 0 {
		args = append(args, "--remote-debugging-address=127.0.0.1")
	}
	args = append(args,
		"--user-data-dir="+effectiveProfileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-blink-features=AutomationControlled",
		"--disable-features=Translate",
		fmt.Sprintf("--window-size=%d,%d", w, h),
	)

	var coop *netproxy.CoopProxy
	if !opts.DisableCoopProxy {
		sysProxy := netproxy.ReadSystemProxy()
		if sysProxy.IsActive() {
			if started, pErr := netproxy.StartCoopProxy(nil, opts.Logf); pErr == nil {
				coop = started
				args = append(args, "--proxy-server=http://"+coop.Addr())
				if opts.Logf != nil {
					opts.Logf("активирован кооперативный прокси-мост %s поверх системного (%s)", coop.Addr(), sysProxy.Describe())
				}
			}
		}
	}

	if opts.Headless {
		args = append(args, "--headless=new")
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		args = append(args, "--no-sandbox", "--disable-setuid-sandbox")
	}
	if opts.InitialURL != "" {
		args = append(args, opts.InitialURL)
	}

	cmd := exec.Command(cand.Path, args...)
	cmd.Dir = effectiveProfileDir
	if opts.Logf != nil {
		opts.Logf("старт %s (port=%d, profile=%s)", cand.Name, debugPort, filepath.Base(effectiveProfileDir))
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		if coop != nil {
			_ = coop.Close()
		}
		return nil, err
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		if coop != nil {
			_ = coop.Close()
		}
		return nil, err
	}
	job := attachProcessJob(cmd)

	done := make(chan struct{})
	wsCh := make(chan string, 1)
	errCh := make(chan error, 1)
	var wsOnce sync.Once
	publishWS := func(u string) {
		if u == "" {
			return
		}
		wsOnce.Do(func() { wsCh <- u })
	}

	var stderrMu sync.Mutex
	var stderrTail string
	appendStderr := func(line string) {
		if line == "" {
			return
		}
		stderrMu.Lock()
		if stderrTail == "" {
			stderrTail = line
		} else {
			stderrTail += "\n" + line
		}
		if len(stderrTail) > 2048 {
			stderrTail = stderrTail[len(stderrTail)-2048:]
		}
		stderrMu.Unlock()
	}
	getStderrTail := func() string {
		stderrMu.Lock()
		defer stderrMu.Unlock()
		return strings.TrimSpace(stderrTail)
	}

	go func() {
		scanner := bufio.NewScanner(stderr)
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, 512*1024)
		found := false
		for scanner.Scan() {
			line := scanner.Text()
			appendStderr(line)
			if !found {
				if m := reDevToolsWS.FindStringSubmatch(line); len(m) == 2 {
					found = true
					publishWS(m[1])
				}
			}
		}
		if !found {
			if u := readDevToolsActivePort(effectiveProfileDir); u != "" {
				found = true
				publishWS(u)
			} else if debugPort > 0 {
				if u := fetchDevToolsWSURL(ctx, debugPort); u != "" {
					found = true
					publishWS(u)
				}
			}
		}
		// Only push an immediate error if we don't have a reserved HTTP debugPort being polled.
		if !found && debugPort == 0 {
			select {
			case errCh <- errors.New("browser exited before exposing DevTools WebSocket endpoint"):
			default:
			}
		}
	}()

	stopPortPoll := make(chan struct{})
	go func() {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPortPoll:
				return
			case <-done:
				return
			case <-ticker.C:
				if debugPort > 0 {
					if u := fetchDevToolsWSURL(ctx, debugPort); u != "" {
						publishWS(u)
						return
					}
				}
				if u := readDevToolsActivePort(effectiveProfileDir); u != "" {
					publishWS(u)
					return
				}
			}
		}
	}()

	var waitMu sync.Mutex
	var waitErr error
	go func() {
		err := cmd.Wait()
		waitMu.Lock()
		waitErr = err
		waitMu.Unlock()
		close(done)
	}()
	getWaitErr := func() error {
		waitMu.Lock()
		defer waitMu.Unlock()
		return waitErr
	}

	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()

	var wsURL string
	parentExitedEarly := false
	select {
	case wsURL = <-wsCh:
		close(stopPortPoll)
	case e := <-errCh:
		close(stopPortPoll)
		_ = cmd.Process.Kill()
		if job != nil {
			job.TerminateAndClose()
		}
		<-done
		if coop != nil {
			_ = coop.Close()
		}
		if tail := getStderrTail(); tail != "" {
			if opts.Logf != nil {
				opts.Logf("stderr браузера при старте: %s", tail)
			}
			return nil, fmt.Errorf("%w (%s)", e, tail)
		}
		return nil, e
	case <-done:
		close(stopPortPoll)
		wErr := getWaitErr()
		// Some Chromium launchers (Edge/Brave) may exit 0 after spawning/re-execing the real browser process.
		if wErr == nil && debugPort > 0 {
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				if u := fetchDevToolsWSURL(ctx, debugPort); u != "" {
					wsURL = u
					parentExitedEarly = true
					break
				}
				if u := readDevToolsActivePort(effectiveProfileDir); u != "" {
					wsURL = u
					parentExitedEarly = true
					break
				}
				time.Sleep(150 * time.Millisecond)
			}
		}
		if wsURL != "" {
			break
		}
		if job != nil {
			job.TerminateAndClose()
		}
		if coop != nil {
			_ = coop.Close()
		}
		exitInfo := "exit 0"
		if wErr != nil {
			exitInfo = wErr.Error()
		}
		tail := getStderrTail()
		if tail != "" {
			if opts.Logf != nil {
				opts.Logf("браузер завершился при старте (%s): %s", exitInfo, tail)
			}
			return nil, fmt.Errorf("browser exited during startup (%s: %s)", exitInfo, tail)
		}
		if opts.Logf != nil {
			opts.Logf("браузер завершился при старте (%s)", exitInfo)
		}
		return nil, fmt.Errorf("browser exited during startup (%s; возможно, профиль занят другим процессом браузера)", exitInfo)
	case <-timer.C:
		close(stopPortPoll)
		_ = cmd.Process.Kill()
		if job != nil {
			job.TerminateAndClose()
		}
		<-done
		if coop != nil {
			_ = coop.Close()
		}
		return nil, errors.New("timed out waiting for browser DevTools WebSocket endpoint")
	case <-ctx.Done():
		close(stopPortPoll)
		_ = cmd.Process.Kill()
		if job != nil {
			job.TerminateAndClose()
		}
		<-done
		if coop != nil {
			_ = coop.Close()
		}
		return nil, ctx.Err()
	}

	sess, err := DialSession(ctx, wsURL)
	if err != nil {
		_ = cmd.Process.Kill()
		if job != nil {
			job.TerminateAndClose()
		}
		<-done
		if coop != nil {
			_ = coop.Close()
		}
		return nil, err
	}

	var watchDone <-chan struct{} = done
	if parentExitedEarly {
		watchDone = sess.Done()
	}

	return &BrowserProcess{
		Candidate: cand,
		Cmd:       cmd,
		WSURL:     wsURL,
		Session:   sess,
		coopProxy: coop,
		jobHandle: job,
		done:      watchDone,
	}, nil
}

// WaitExit waits until the browser process terminates.
func (b *BrowserProcess) Done() <-chan struct{} {
	return b.done
}

// Close asks Chrome/Edge to shut down via Browser.close and kills it if it lingers.
func (b *BrowserProcess) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()

	if b.coopProxy != nil {
		defer b.coopProxy.Close()
	}
	if b.jobHandle != nil {
		defer func() {
			b.jobHandle.TerminateAndClose()
			time.Sleep(150 * time.Millisecond)
		}()
	}

	if b.Session != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = b.Session.Call(ctx, "Browser.close", nil, nil)
		cancel()
		_ = b.Session.Close()
	}

	select {
	case <-b.done:
		return nil
	case <-time.After(3 * time.Second):
		if b.Cmd != nil && b.Cmd.Process != nil {
			_ = b.Cmd.Process.Kill()
		}
		select {
		case <-b.done:
		case <-time.After(2 * time.Second):
		}
		return nil
	}
}
