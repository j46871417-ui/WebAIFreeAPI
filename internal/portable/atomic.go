package portable

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DefaultStateDir resolves the user-writable state directory for WebAIFreeAPI v2.
func DefaultStateDir() string {
	if env := strings.TrimSpace(os.Getenv("WEBAIFREE_STATE_DIR")); env != "" {
		return filepath.Clean(env)
	}
	if runtime.GOOS == "windows" {
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(local, "WebAIFreeAPI")
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "AppData", "Local", "WebAIFreeAPI")
		}
	}
	if runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "WebAIFreeAPI")
		}
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "WebAIFreeAPI")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "state", "WebAIFreeAPI")
	}
	return filepath.Join(os.TempDir(), "WebAIFreeAPI")
}

// WriteFileAtomic writes data to a sibling temporary file, fsyncs, and atomically replaces path.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".atomic-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(perm)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceFile(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
