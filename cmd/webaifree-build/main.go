package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"webaifree.local/v2/internal/buildinfo"
)

type buildTarget struct {
	goos string
	arch string
}

type zipEntrySpec struct {
	name string
	data []byte
	mode os.FileMode
}

type checksumFileEntry struct {
	Name   string `json:"name"`
	Sha256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

var fixedArchiveTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "audit" {
		if err := auditIndex(); err != nil {
			fmt.Fprintln(os.Stderr, "AUDIT FAIL:", err)
			os.Exit(1)
		}
		return
	}

	defaultTarget := runtime.GOOS + "/" + runtime.GOARCH
	targetFlag := flag.String("target", defaultTarget, "build target os/arch or 'all'")
	outDirFlag := flag.String("out", filepath.Join("dist-portable", "v2"), "output directory")
	runTestsFlag := flag.Bool("test", false, "run Go unit and integration tests before packaging")
	winNativeFlag := flag.Bool("windows-native", false, "compile native Windows FluentUI EXE via csc.exe")
	nativeChecksFlag := flag.Bool("native-checks", false, "compile and execute native C# UI and security checks")
	sourceFlag := flag.Bool("source", false, "package clean allowlisted source archive")
	flag.Parse()

	if err := runBuild(*targetFlag, *outDirFlag, *runTestsFlag, *winNativeFlag, *nativeChecksFlag, *sourceFlag); err != nil {
		fmt.Fprintln(os.Stderr, "BUILD FAIL:", err)
		os.Exit(1)
	}
}

func runBuild(targetSpec, outDir string, runTests, winNative, nativeChecks, includeSource bool) error {
	if *(&runTests) {
		fmt.Println("==> Running Go tests (CGO_ENABLED=0 go test ./...)...")
		if err := runCmd(".", []string{"CGO_ENABLED=0"}, "go", "test", "./..."); err != nil {
			return fmt.Errorf("go test failed: %w", err)
		}
	}

	absOut, err := filepath.Abs(outDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absOut, 0o755); err != nil {
		return err
	}

	targets, err := parseTargets(targetSpec)
	if err != nil {
		return err
	}

	docs := loadLicenseDocs()

	var windowsCheckReady bool
	for _, tgt := range targets {
		switch tgt.goos {
		case "windows":
			if err := buildWindowsTarget(tgt, absOut, winNative, docs); err != nil {
				return err
			}
			windowsCheckReady = winNative
		case "linux":
			if err := buildLinuxTarget(tgt, absOut, docs); err != nil {
				return err
			}
		case "darwin":
			if err := buildDarwinTarget(tgt, absOut, docs); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported target OS: %s", tgt.goos)
		}
	}

	if includeSource {
		if err := buildSourceArchive(absOut); err != nil {
			return err
		}
	}

	if nativeChecks {
		if runtime.GOOS != "windows" {
			return errors.New("-native-checks can only execute on Windows")
		}
		if !windowsCheckReady {
			return errors.New("-native-checks requires -windows-native (and a windows target)")
		}
		if err := runNativeChecks(absOut); err != nil {
			return err
		}
	}

	if err := writeChecksums(absOut); err != nil {
		return err
	}

	fmt.Printf("==> Build complete in %s\n", absOut)
	return nil
}

func parseTargets(spec string) ([]buildTarget, error) {
	if strings.EqualFold(strings.TrimSpace(spec), "all") {
		return []buildTarget{
			{goos: "windows", arch: "amd64"},
			{goos: "darwin", arch: "amd64"},
			{goos: "darwin", arch: "arm64"},
			{goos: "linux", arch: "amd64"},
			{goos: "linux", arch: "arm64"},
		}, nil
	}
	var out []buildTarget
	for _, part := range strings.Split(spec, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		seg := strings.Split(p, "/")
		if len(seg) != 2 {
			return nil, fmt.Errorf("invalid target %q (expected os/arch)", p)
		}
		out = append(out, buildTarget{goos: seg[0], arch: seg[1]})
	}
	if len(out) == 0 {
		return nil, errors.New("no targets specified")
	}
	return out, nil
}

func loadLicenseDocs() []zipEntrySpec {
	var docs []zipEntrySpec
	for _, name := range []string{"README.md", "LICENSE", "THIRD_PARTY_NOTICES.md"} {
		data, err := os.ReadFile(name)
		if err == nil {
			docs = append(docs, zipEntrySpec{name: name, data: data, mode: 0o644})
		}
	}
	modLicenses := map[string]string{
		"github.com/ebitengine/purego": "LICENSE-purego.txt",
		"github.com/tetratelabs/wazero": "LICENSE-wazero.txt",
	}
	keys := []string{"github.com/ebitengine/purego", "github.com/tetratelabs/wazero"}
	for _, mod := range keys {
		outName := modLicenses[mod]
		cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", mod)
		out, err := cmd.Output()
		if err != nil {
			continue
		}
		dir := strings.TrimSpace(string(out))
		if dir == "" {
			continue
		}
		lic, err := os.ReadFile(filepath.Join(dir, "LICENSE"))
		if err == nil {
			docs = append(docs, zipEntrySpec{name: outName, data: lic, mode: 0o644})
		}
	}
	return docs
}

func buildGoBinary(goos, arch, outPath string) ([]byte, error) {
	fmt.Printf("==> Building Go binary %s/%s -> %s\n", goos, arch, filepath.Base(outPath))
	env := []string{
		"GOOS=" + goos,
		"GOARCH=" + arch,
		"CGO_ENABLED=0",
	}
	if err := runCmd(".", env, "go", "build", "-trimpath", "-buildvcs=false", "-mod=readonly", "-ldflags", "-s -w -buildid=", "-o", outPath, "./cmd/webaifree"); err != nil {
		return nil, fmt.Errorf("go build %s/%s failed: %w", goos, arch, err)
	}
	return os.ReadFile(outPath)
}

func locateCscExe() (string, error) {
	windir := os.Getenv("WINDIR")
	if windir == "" {
		windir = `C:\Windows`
	}
	candidates := []string{
		filepath.Join(windir, "Microsoft.NET", "Framework64", "v4.0.30319", "csc.exe"),
		filepath.Join(windir, "Microsoft.NET", "Framework", "v4.0.30319", "csc.exe"),
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("stock .NET Framework csc.exe not found")
}

func buildWindowsTarget(tgt buildTarget, outDir string, winNative bool, docs []zipEntrySpec) error {
	coreOut := filepath.Join(outDir, "webaifree-core.exe")
	coreBytes, err := buildGoBinary(tgt.goos, tgt.arch, coreOut)
	if err != nil {
		return err
	}

	if !winNative {
		entries := []zipEntrySpec{
			{name: "webaifree-core.exe", data: coreBytes, mode: 0o755},
		}
		entries = append(entries, docs...)
		zipPath := filepath.Join(outDir, fmt.Sprintf("WebAIFreeAPI-Portable-%s-%s.zip", tgt.goos, tgt.arch))
		return writeDeterministicZip(zipPath, entries)
	}

	if runtime.GOOS != "windows" {
		return errors.New("-windows-native compilation via stock csc.exe requires Windows")
	}
	csc, err := locateCscExe()
	if err != nil {
		return err
	}

	csFiles, err := filepath.Glob(filepath.Join("src", "*.cs"))
	if err != nil || len(csFiles) == 0 {
		return errors.New("no C# sources found under src/*.cs")
	}
	sort.Strings(csFiles)

	exePath := filepath.Join(outDir, "DagamiAIFree.exe")
	args := []string{
		"/nologo",
		"/target:winexe",
		"/platform:anycpu",
		"/optimize+",
		"/utf8output",
		"/reference:System.dll",
		"/reference:System.Core.dll",
		"/reference:System.Drawing.dll",
		"/reference:System.Windows.Forms.dll",
		"/reference:System.Security.dll",
		"/reference:System.Web.Extensions.dll",
		"/reference:System.Xml.dll",
		"/win32manifest:" + filepath.Join("src", "app.manifest"),
		"/win32icon:" + filepath.Join("assets", "webaifreeapi.ico"),
		"/resource:" + filepath.Join("assets", "webaifreeapi.ico") + ",WebAIFreeAPI.ico",
		"/resource:" + filepath.Join("assets", "icon-64.png") + ",WebAIFreeAPI.png",
		"/out:" + exePath,
	}
	args = append(args, csFiles...)

	fmt.Printf("==> Compiling native FluentUI EXE -> %s\n", filepath.Base(exePath))
	if err := runCmd(".", nil, csc, args...); err != nil {
		return fmt.Errorf("csc.exe failed: %w", err)
	}

	guiBytes, err := os.ReadFile(exePath)
	if err != nil {
		return err
	}

	recoveryPath := filepath.Join(outDir, "DagamiAIFreeRecovery.exe")
	uninstallPath := filepath.Join(outDir, "DagamiAIFreeUninstall.exe")
	if err := os.WriteFile(recoveryPath, guiBytes, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(uninstallPath, guiBytes, 0o755); err != nil {
		return err
	}

	nativeChecksums := map[string]checksumFileEntry{
		"DagamiAIFree.exe":          makeChecksumEntry("DagamiAIFree.exe", guiBytes),
		"DagamiAIFreeRecovery.exe":  makeChecksumEntry("DagamiAIFreeRecovery.exe", guiBytes),
		"DagamiAIFreeUninstall.exe": makeChecksumEntry("DagamiAIFreeUninstall.exe", guiBytes),
		"webaifree-core.exe":        makeChecksumEntry("webaifree-core.exe", coreBytes),
	}
	nativeJSON, err := json.MarshalIndent(nativeChecksums, "", "  ")
	if err != nil {
		return err
	}
	nativeJSON = append(nativeJSON, '\n')
	if err := os.WriteFile(filepath.Join(outDir, "SHA256-native.json"), nativeJSON, 0o644); err != nil {
		return err
	}

	entries := []zipEntrySpec{
		{name: "DagamiAIFree.exe", data: guiBytes, mode: 0o755},
		{name: "DagamiAIFreeRecovery.exe", data: guiBytes, mode: 0o755},
		{name: "DagamiAIFreeUninstall.exe", data: guiBytes, mode: 0o755},
		{name: "webaifree-core.exe", data: coreBytes, mode: 0o755},
		{name: "SHA256-native.json", data: nativeJSON, mode: 0o644},
	}
	entries = append(entries, docs...)

	zipName := fmt.Sprintf("DagamiAIFree-%s-windows.zip", buildinfo.ReleaseTag)
	return writeDeterministicZip(filepath.Join(outDir, zipName), entries)
}

func buildLinuxTarget(tgt buildTarget, outDir string, docs []zipEntrySpec) error {
	tmpDir, err := os.MkdirTemp("", "wafa-linux-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	binPath := filepath.Join(tmpDir, "DagamiAIFree")
	binBytes, err := buildGoBinary(tgt.goos, tgt.arch, binPath)
	if err != nil {
		return err
	}

	entries := []zipEntrySpec{
		{name: "DagamiAIFree", data: binBytes, mode: 0o755},
		{name: "DagamiAIFreeRecovery", data: binBytes, mode: 0o755},
	}
	for _, script := range []string{"install-linux.sh", "uninstall-linux.sh"} {
		raw, err := os.ReadFile(filepath.Join("scripts", script))
		if err != nil {
			return fmt.Errorf("reading %s: %w", script, err)
		}
		raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		entries = append(entries, zipEntrySpec{name: script, data: raw, mode: 0o755})
	}
	if iconBytes, err := os.ReadFile(filepath.Join("assets", "icon-64.png")); err == nil {
		entries = append(entries, zipEntrySpec{name: "dagami-ai-free.png", data: iconBytes, mode: 0o644})
	}
	entries = append(entries, docs...)
	zipPath := filepath.Join(outDir, fmt.Sprintf("DagamiAIFree-%s-linux-%s.zip", buildinfo.ReleaseTag, tgt.arch))
	return writeDeterministicZip(zipPath, entries)
}

func buildDarwinTarget(tgt buildTarget, outDir string, docs []zipEntrySpec) error {
	tmpDir, err := os.MkdirTemp("", "wafa-darwin-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	binPath := filepath.Join(tmpDir, "DagamiAIFree")
	binBytes, err := buildGoBinary(tgt.goos, tgt.arch, binPath)
	if err != nil {
		return err
	}

	mainPlist := buildDarwinInfoPlist("Dagami AI Free", "DagamiAIFree", "com.dagami.aifree.v2")
	recPlist := buildDarwinInfoPlist("Dagami AI Free Recovery", "DagamiAIFreeRecovery", "com.dagami.aifree.v2.recovery")

	entries := []zipEntrySpec{
		{name: "Dagami AI Free.app/Contents/Info.plist", data: []byte(mainPlist), mode: 0o644},
		{name: "Dagami AI Free.app/Contents/MacOS/DagamiAIFree", data: binBytes, mode: 0o755},
		{name: "Dagami AI Free Recovery.app/Contents/Info.plist", data: []byte(recPlist), mode: 0o644},
		{name: "Dagami AI Free Recovery.app/Contents/MacOS/DagamiAIFreeRecovery", data: binBytes, mode: 0o755},
	}
	entries = append(entries, docs...)
	zipPath := filepath.Join(outDir, fmt.Sprintf("DagamiAIFree-%s-darwin-%s.zip", buildinfo.ReleaseTag, tgt.arch))
	return writeDeterministicZip(zipPath, entries)
}

func buildDarwinInfoPlist(bundleName, execName, bundleID string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDisplayName</key>
	<string>%s</string>
	<key>CFBundleExecutable</key>
	<string>%s</string>
	<key>CFBundleIdentifier</key>
	<string>%s</string>
	<key>CFBundleName</key>
	<string>%s</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>%s</string>
	<key>CFBundleVersion</key>
	<string>%s</string>
	<key>NSHighResolutionCapable</key>
	<true/>
</dict>
</plist>
`, bundleName, execName, bundleID, bundleName, buildinfo.Version, buildinfo.Version)
}

func buildSourceArchive(outDir string) error {
	stageOut, err := exec.Command("git", "ls-files", "-s", "-z").Output()
	if err != nil {
		return fmt.Errorf("git ls-files for source package failed: %w", err)
	}
	entries, err := parseStagedEntries(stageOut)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })

	var zipEntries []zipEntrySpec
	for _, e := range entries {
		if isForbiddenPath(e.path) {
			return fmt.Errorf("refusing forbidden path in source archive: %s", e.path)
		}
		data, err := os.ReadFile(filepath.FromSlash(e.path))
		if err != nil {
			return fmt.Errorf("reading staged source %s: %w", e.path, err)
		}
		sample := data
		if len(sample) > 8192 {
			sample = sample[:8192]
		}
		if bytes.IndexByte(sample, 0) == -1 && !shouldSkipSecretScan(e.path) {
			for _, pat := range secretPatterns {
				if pat.re.Match(data) {
					return fmt.Errorf("refusing source archive containing %s in %s", pat.name, e.path)
				}
			}
		}
		mode := os.FileMode(0o644)
		if e.mode == "100755" {
			mode = 0o755
		}
		zipEntries = append(zipEntries, zipEntrySpec{
			name: "DagamiAIFree-" + buildinfo.ReleaseTag + "/" + e.path,
			data: data,
			mode: mode,
		})
	}
	zipPath := filepath.Join(outDir, fmt.Sprintf("dagami-ai-free-%s-source.zip", buildinfo.ReleaseTag))
	return writeDeterministicZip(zipPath, zipEntries)
}

func runNativeChecks(outDir string) error {
	csc, err := locateCscExe()
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "wafa-native-checks-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	for _, name := range []string{"DagamiAIFree.exe", "webaifree-core.exe"} {
		srcBytes, err := os.ReadFile(filepath.Join(outDir, name))
		if err != nil {
			return fmt.Errorf("copying %s for native checks: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, name), srcBytes, 0o755); err != nil {
			return err
		}
	}

	checks := []struct {
		name string
		src  string
	}{
		{name: "LocalUiChecks", src: filepath.Join("tests", "native", "LocalUiChecks.cs")},
		{name: "SecurityReviewChecks", src: filepath.Join("tests", "native", "SecurityReviewChecks.cs")},
	}

	refExe := filepath.Join(tmpDir, "DagamiAIFree.exe")
	for _, chk := range checks {
		outExe := filepath.Join(tmpDir, chk.name+".exe")
		args := []string{
			"/nologo",
			"/target:exe",
			"/platform:anycpu",
			"/utf8output",
			"/reference:" + refExe,
			"/reference:System.dll",
			"/reference:System.Core.dll",
			"/reference:System.Drawing.dll",
			"/reference:System.Windows.Forms.dll",
			"/reference:System.Security.dll",
			"/reference:System.Web.Extensions.dll",
			"/reference:System.Xml.dll",
			"/out:" + outExe,
			chk.src,
		}
		fmt.Printf("==> Compiling native check %s\n", chk.name)
		if err := runCmd(".", nil, csc, args...); err != nil {
			return fmt.Errorf("compiling %s failed: %w", chk.name, err)
		}

		fmt.Printf("==> Running native check %s\n", chk.name)
		cmd := exec.Command(outExe)
		cmd.Dir = tmpDir
		out, err := cmd.CombinedOutput()
		text := strings.TrimSpace(string(out))
		if text != "" {
			fmt.Println(text)
		}
		if err != nil || !strings.Contains(text, "PASS:") {
			return fmt.Errorf("%s failed (err=%v)", chk.name, err)
		}
	}

	previewDir := filepath.Join(outDir, "previews")
	if err := os.MkdirAll(previewDir, 0o755); err != nil {
		return err
	}
	for _, png := range []string{"local-providers.png", "local-chat.png", "dark-providers.png", "dark-api.png"} {
		data, err := os.ReadFile(filepath.Join(tmpDir, png))
		if err != nil {
			return fmt.Errorf("missing generated UI preview %s: %w", png, err)
		}
		if err := os.WriteFile(filepath.Join(previewDir, png), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func makeChecksumEntry(name string, data []byte) checksumFileEntry {
	sum := sha256.Sum256(data)
	return checksumFileEntry{
		Name:   name,
		Sha256: hex.EncodeToString(sum[:]),
		Size:   int64(len(data)),
	}
}

func writeChecksums(outDir string) error {
	dirEntries, err := os.ReadDir(outDir)
	if err != nil {
		return err
	}
	var names []string
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".exe") {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	var list []checksumFileEntry
	var txt strings.Builder
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(outDir, name))
		if err != nil {
			return err
		}
		entry := makeChecksumEntry(name, data)
		list = append(list, entry)
		fmt.Fprintf(&txt, "%s  %s\n", entry.Sha256, entry.Name)
	}

	if err := os.WriteFile(filepath.Join(outDir, "SHA256SUMS.txt"), []byte(txt.String()), 0o644); err != nil {
		return err
	}
	jsonBytes, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	jsonBytes = append(jsonBytes, '\n')
	return os.WriteFile(filepath.Join(outDir, "SHA256SUMS.json"), jsonBytes, 0o644)
}

func writeDeterministicZip(zipPath string, entries []zipEntrySpec) error {
	sorted := make([]zipEntrySpec, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].name < sorted[j].name })

	tmpPath := zipPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	for _, e := range sorted {
		hdr := &zip.FileHeader{
			Name:     e.name,
			Method:   zip.Deflate,
			Modified: fixedArchiveTime,
		}
		hdr.SetMode(e.mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if _, err := io.Copy(w, bytes.NewReader(e.data)); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, zipPath)
}

func runCmd(dir string, extraEnv []string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		fmt.Print(string(out))
		if out[len(out)-1] != '\n' {
			fmt.Println()
		}
	}
	return err
}
