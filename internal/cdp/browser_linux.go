//go:build linux

package cdp

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// DetectDefaultBrowserID inspects xdg-settings on Linux.
func DetectDefaultBrowserID() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "xdg-settings", "get", "default-web-browser").Output()
	if err != nil {
		return ""
	}
	val := strings.ToLower(strings.TrimSpace(string(out)))
	switch {
	case strings.Contains(val, "yandex"):
		return "yandex"
	case strings.Contains(val, "brave"):
		return "brave"
	case strings.Contains(val, "chrome"):
		return "chrome"
	case strings.Contains(val, "edge"):
		return "edge"
	case strings.Contains(val, "chromium-gost"):
		return "chromium-gost"
	case strings.Contains(val, "chromium"):
		return "chromium"
	case strings.Contains(val, "vivaldi"):
		return "vivaldi"
	case strings.Contains(val, "firefox"):
		return "firefox"
	default:
		return val
	}
}

func platformBrowserCandidates() []BrowserCandidate {
	type entry struct {
		id, name string
		bins     []string
	}
	defs := []entry{
		{id: "brave", name: "Brave", bins: []string{"brave-browser", "brave"}},
		{id: "chrome", name: "Google Chrome", bins: []string{"google-chrome", "google-chrome-stable"}},
		{id: "chromium", name: "Chromium", bins: []string{"chromium", "chromium-browser"}},
		{id: "chromium-gost", name: "Chromium-Gost", bins: []string{"chromium-gost", "chromium-gost-stable"}},
		{id: "yandex", name: "Yandex Browser", bins: []string{"yandex-browser", "yandex-browser-stable"}},
		{id: "vivaldi", name: "Vivaldi", bins: []string{"vivaldi", "vivaldi-stable"}},
		{id: "edge", name: "Microsoft Edge", bins: []string{"microsoft-edge", "microsoft-edge-stable"}},
	}
	var out []BrowserCandidate
	for _, d := range defs {
		for _, bin := range d.bins {
			if p, err := exec.LookPath(bin); err == nil {
				out = append(out, BrowserCandidate{ID: d.id, Name: d.name, Path: p})
				break
			}
		}
	}
	return out
}

func attachProcessJob(_ *exec.Cmd) interface{ TerminateAndClose() } {
	return nil
}
