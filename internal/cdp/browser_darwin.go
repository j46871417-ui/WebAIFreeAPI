//go:build darwin

package cdp

import (
	"os"
	"os/exec"
)

// DetectDefaultBrowserID returns best-effort default browser hint on macOS.
func DetectDefaultBrowserID() string {
	return ""
}

func platformBrowserCandidates() []BrowserCandidate {
	defs := []BrowserCandidate{
		{ID: "brave", Name: "Brave", Path: "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
		{ID: "chrome", Name: "Google Chrome", Path: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
		{ID: "edge", Name: "Microsoft Edge", Path: "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
		{ID: "chromium", Name: "Chromium", Path: "/Applications/Chromium.app/Contents/MacOS/Chromium"},
	}
	var out []BrowserCandidate
	for _, d := range defs {
		if st, err := os.Stat(d.Path); err == nil && !st.IsDir() {
			out = append(out, d)
		}
	}
	return out
}

func attachProcessJob(_ *exec.Cmd) interface{ TerminateAndClose() } {
	return nil
}
