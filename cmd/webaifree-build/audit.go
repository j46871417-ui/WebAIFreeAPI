package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

const emptyBlobSHA = "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"
const maxTrackedBlobBytes = 32 << 20

var requiredTrackedFiles = []string{
	"go.mod",
	"go.sum",
	"AGENTS.md",
	"SOURCE_POLICY.md",
	"THIRD_PARTY_NOTICES.md",
	"cmd/webaifree/main.go",
	"cmd/webaifree-build/main.go",
	"src/Program.cs",
	"src/MainForm.cs",
	"src/FluentUi.cs",
	"src/CoreBridge.cs",
	"src/app.manifest",
	"assets/webaifreeapi.ico",
	"assets/icon-64.png",
}

type secretPattern struct {
	name string
	re   *regexp.Regexp
}

var secretPatterns = []secretPattern{
	{name: "GitHub token", re: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b`)},
	{name: "Telegram bot token", re: regexp.MustCompile(`\b\d{8,11}:[A-Za-z0-9_-]{35}\b`)},
	{name: "OpenAI API key", re: regexp.MustCompile(`\bsk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{24,}\b`)},
	{name: "AWS access key", re: regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{name: "Google API key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{name: "PEM private key", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{name: "WebAIFreeAPI token", re: regexp.MustCompile(`\bwafa_[a-fA-F0-9]{32,}\b`)},
}

type stagedEntry struct {
	mode string
	sha  string
	path string
}

func auditIndex() error {
	ignoredOut, err := exec.Command("git", "ls-files", "-ci", "--exclude-standard", "-z").Output()
	if err != nil {
		return fmt.Errorf("git ls-files ignored check failed: %w", err)
	}
	if len(ignoredOut) > 0 {
		ignored := splitNullStrings(ignoredOut)
		return fmt.Errorf("tracked ignored files detected: %s", strings.Join(ignored, ", "))
	}

	stageOut, err := exec.Command("git", "ls-files", "-s", "-z").Output()
	if err != nil {
		return fmt.Errorf("git ls-files staged check failed: %w", err)
	}

	entries, err := parseStagedEntries(stageOut)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("git index has no staged files")
	}

	seenPaths := make(map[string]bool, len(entries))
	seenSHAs := make(map[string]string, len(entries))

	for _, e := range entries {
		seenPaths[e.path] = true
		if isForbiddenPath(e.path) {
			return fmt.Errorf("forbidden legacy or runtime artifact staged: %s", e.path)
		}
		if e.sha != emptyBlobSHA {
			if prev, exists := seenSHAs[e.sha]; exists {
				return fmt.Errorf("duplicate non-empty staged blobs (%s == %s)", prev, e.path)
			}
			seenSHAs[e.sha] = e.path
		}
	}

	for _, req := range requiredTrackedFiles {
		if !seenPaths[req] {
			return fmt.Errorf("required tracked file missing from index: %s", req)
		}
	}

	if err := inspectStagedBlobs(entries); err != nil {
		return err
	}

	fmt.Printf("PASS: %d staged files; no ignored, duplicate or recognized secret material\n", len(entries))
	return nil
}

func splitNullStrings(raw []byte) []string {
	parts := bytes.Split(raw, []byte{0})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) > 0 {
			out = append(out, string(p))
		}
	}
	return out
}

func parseStagedEntries(raw []byte) ([]stagedEntry, error) {
	items := splitNullStrings(raw)
	entries := make([]stagedEntry, 0, len(items))
	for _, rec := range items {
		tab := strings.IndexByte(rec, '\t')
		if tab <= 0 {
			return nil, fmt.Errorf("malformed git ls-files record: %q", rec)
		}
		meta := strings.Fields(rec[:tab])
		if len(meta) != 3 {
			return nil, fmt.Errorf("unexpected git index metadata: %q", rec[:tab])
		}
		mode, sha, stage := meta[0], meta[1], meta[2]
		filePath := strings.ReplaceAll(rec[tab+1:], "\\", "/")
		if stage != "0" {
			return nil, fmt.Errorf("unmerged git index entry (stage %s): %s", stage, filePath)
		}
		if mode == "120000" {
			return nil, fmt.Errorf("tracked symlink forbidden: %s", filePath)
		}
		entries = append(entries, stagedEntry{mode: mode, sha: sha, path: filePath})
	}
	return entries, nil
}

func isForbiddenPath(filePath string) bool {
	lower := strings.ToLower(filePath)
	segments := []string{"node_modules/", "webview2-sdk/", "__pycache__/"}
	for _, seg := range segments {
		if strings.HasPrefix(lower, seg) || strings.Contains(lower, "/"+seg) {
			return true
		}
	}
	names := []string{"package.json", "package-lock.json"}
	for _, name := range names {
		if lower == name || strings.HasSuffix(lower, "/"+name) {
			return true
		}
	}
	exts := []string{".mjs", ".vsix", ".node", ".pyc"}
	for _, ext := range exts {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func shouldSkipSecretScan(filePath string) bool {
	lower := strings.ToLower(filePath)
	if lower == ".gitleaks.toml" {
		return true
	}
	if strings.HasPrefix(lower, "tests/") || strings.HasSuffix(lower, "_test.go") {
		return true
	}
	return false
}

func inspectStagedBlobs(entries []stagedEntry) error {
	cmd := exec.Command("git", "cat-file", "--batch")
	var reqBuf bytes.Buffer
	for _, e := range entries {
		reqBuf.WriteString(e.sha)
		reqBuf.WriteByte('\n')
	}
	cmd.Stdin = &reqBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git cat-file start failed: %w", err)
	}

	reader := bufio.NewReader(stdout)
	for _, e := range entries {
		header, err := reader.ReadString('\n')
		if err != nil {
			_ = cmd.Wait()
			return fmt.Errorf("reading cat-file header for %s: %w", e.path, err)
		}
		parts := strings.Fields(strings.TrimSpace(header))
		if len(parts) < 3 || parts[1] != "blob" {
			_ = cmd.Wait()
			return fmt.Errorf("unexpected git object header for %s: %q", e.path, strings.TrimSpace(header))
		}
		size, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil || size < 0 {
			_ = cmd.Wait()
			return fmt.Errorf("invalid blob size for %s: %q", e.path, parts[2])
		}
		if size > maxTrackedBlobBytes {
			_ = cmd.Wait()
			return fmt.Errorf("staged blob exceeds 32 MiB (%d bytes): %s", size, e.path)
		}
		content := make([]byte, size)
		if _, err := io.ReadFull(reader, content); err != nil {
			_ = cmd.Wait()
			return fmt.Errorf("reading blob payload for %s: %w", e.path, err)
		}
		if _, err := reader.ReadByte(); err != nil {
			_ = cmd.Wait()
			return fmt.Errorf("reading trailing newline for %s: %w", e.path, err)
		}

		sample := content
		if len(sample) > 8192 {
			sample = sample[:8192]
		}
		if bytes.IndexByte(sample, 0) != -1 {
			continue
		}
		if shouldSkipSecretScan(e.path) {
			continue
		}
		for _, pat := range secretPatterns {
			if pat.re.Match(content) {
				_ = cmd.Wait()
				return fmt.Errorf("recognized secret pattern (%s) in %s", pat.name, e.path)
			}
		}
	}

	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git cat-file failed (%w): %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
