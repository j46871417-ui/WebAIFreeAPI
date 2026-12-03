package portable

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"webaifree.local/v2/internal/buildinfo"
	"webaifree.local/v2/internal/netproxy"
)

const (
	// MaxUpdateBytes caps any downloaded release binary/archive at 128 MiB.
	MaxUpdateBytes = 128 * 1024 * 1024
	// MaxUpdateRedirects caps manual redirect hops.
	MaxUpdateRedirects = 6
)

var (
	allowedGitHubHosts = map[string]bool{
		"api.github.com":                    true,
		"github.com":                        true,
		"release-assets.githubusercontent.com": true,
		"objects.githubusercontent.com":     true,
	}
	reSHA256Hex = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	reSemver    = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
)

// ReleaseAsset describes a verified GitHub release file.
type ReleaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// ReleaseInfo summarizes a validated GitHub release candidate.
type ReleaseInfo struct {
	Tag        string         `json:"tag"`
	PageURL    string         `json:"pageUrl"`
	Prerelease bool           `json:"prerelease"`
	Newer      bool           `json:"newer"`
	Assets     []ReleaseAsset `json:"assets"`
}

// AllowedReleaseURL validates that a URL points exclusively over HTTPS port 443 to an allowlisted GitHub host.
func AllowedReleaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid release URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, fmt.Errorf("disallowed release URL scheme: %q", u.Scheme)
	}
	if u.User != nil {
		return nil, errors.New("credentials in release URL are disallowed")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" && port != "443" {
		return nil, fmt.Errorf("disallowed release port: %q", port)
	}
	if !allowedGitHubHosts[host] {
		return nil, fmt.Errorf("disallowed release host: %q", host)
	}
	return u, nil
}

// CompareSemver compares two vX.Y.Z[-pre] strings (-1, 0, +1).
func CompareSemver(a, b string) (int, error) {
	ma := reSemver.FindStringSubmatch(strings.TrimSpace(a))
	mb := reSemver.FindStringSubmatch(strings.TrimSpace(b))
	if ma == nil || mb == nil {
		return 0, errors.New("invalid semver version")
	}
	for idx := 1; idx <= 3; idx++ {
		va, _ := strconv.Atoi(ma[idx])
		vb, _ := strconv.Atoi(mb[idx])
		if va < vb {
			return -1, nil
		}
		if va > vb {
			return 1, nil
		}
	}
	pa, pb := ma[4], mb[4]
	if pa == pb {
		return 0, nil
	}
	if pa == "" {
		return 1, nil
	}
	if pb == "" {
		return -1, nil
	}
	la, lb := strings.Split(pa, "."), strings.Split(pb, ".")
	for i := 0; i < len(la) && i < len(lb); i++ {
		na, errA := strconv.Atoi(la[i])
		nb, errB := strconv.Atoi(lb[i])
		if errA == nil && errB == nil {
			if na < nb {
				return -1, nil
			}
			if na > nb {
				return 1, nil
			}
			continue
		}
		if errA == nil && errB != nil {
			return -1, nil
		}
		if errA != nil && errB == nil {
			return 1, nil
		}
		if la[i] < lb[i] {
			return -1, nil
		}
		if la[i] > lb[i] {
			return 1, nil
		}
	}
	if len(la) < len(lb) {
		return -1, nil
	}
	if len(la) > len(lb) {
		return 1, nil
	}
	return 0, nil
}

// VerifyDownloadSHA256 enforces a non-empty 64-hex SHA-256 checksum against file at path.
func VerifyDownloadSHA256(path, expectedHex string) error {
	expected := strings.ToLower(strings.TrimSpace(expectedHex))
	if !reSHA256Hex.MatchString(expected) {
		return errors.New("missing or invalid expected SHA-256 digest")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != expected {
		return fmt.Errorf("SHA-256 mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

func fetchAllowedHTTPS(ctx context.Context, initialURL string, maxBytes int64) ([]byte, error) {
	client := &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			Proxy:       netproxy.NewDefaultResolver().HTTPProxyFunc(),
			DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	current := initialURL
	for hop := 0; hop < MaxUpdateRedirects; hop++ {
		parsed, err := AllowedReleaseURL(current)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", buildinfo.ProductName+"/"+buildinfo.Version)
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			if loc == "" {
				return nil, errors.New("redirect missing Location header")
			}
			nextURL, err := parsed.Parse(loc)
			if err != nil {
				return nil, err
			}
			current = nextURL.String()
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("GitHub HTTP %d", resp.StatusCode)
		}
		if resp.ContentLength > maxBytes {
			return nil, fmt.Errorf("release payload exceeds %d bytes", maxBytes)
		}
		limited := io.LimitReader(resp.Body, maxBytes+1)
		body, err := io.ReadAll(limited)
		if err != nil {
			return nil, err
		}
		if int64(len(body)) > maxBytes {
			return nil, fmt.Errorf("release payload exceeded %d bytes", maxBytes)
		}
		return body, nil
	}
	return nil, errors.New("too many release redirects")
}

// CheckLatestRelease queries GitHub Releases with strict host validation.
func CheckLatestRelease(ctx context.Context, currentVersion string, includePrereleases bool) (*ReleaseInfo, error) {
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases?per_page=20", buildinfo.RepoOwner, buildinfo.RepoName)
	raw, err := fetchAllowedHTTPS(ctx, apiURL, 4*1024*1024)
	if err != nil {
		return nil, err
	}
	return SelectLatestReleaseJSON(raw, currentVersion, includePrereleases)
}

// SelectLatestReleaseJSON parses GitHub releases JSON and validates URLs & digests.
func SelectLatestReleaseJSON(raw []byte, currentVersion string, includePrereleases bool) (*ReleaseInfo, error) {
	var releases []struct {
		TagName    string `json:"tag_name"`
		HTMLURL    string `json:"html_url"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Size               int64  `json:"size"`
			Digest             string `json:"digest"`
			State              string `json:"state"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(raw, &releases); err != nil {
		return nil, err
	}
	var best *ReleaseInfo
	for _, r := range releases {
		if r.Draft || (!includePrereleases && r.Prerelease) {
			continue
		}
		if _, err := CompareSemver(r.TagName, currentVersion); err != nil {
			continue
		}
		if _, err := AllowedReleaseURL(r.HTMLURL); err != nil {
			continue
		}
		var assets []ReleaseAsset
		for _, a := range r.Assets {
			if a.State != "" && a.State != "uploaded" {
				continue
			}
			if _, err := AllowedReleaseURL(a.BrowserDownloadURL); err != nil {
				continue
			}
			sha := strings.TrimPrefix(strings.TrimSpace(a.Digest), "sha256:")
			if !reSHA256Hex.MatchString(sha) {
				continue
			}
			if a.Size <= 0 || a.Size > MaxUpdateBytes {
				continue
			}
			assets = append(assets, ReleaseAsset{
				Name:   a.Name,
				URL:    a.BrowserDownloadURL,
				Size:   a.Size,
				SHA256: strings.ToLower(sha),
			})
		}
		cmp, _ := CompareSemver(r.TagName, currentVersion)
		info := &ReleaseInfo{
			Tag:        r.TagName,
			PageURL:    r.HTMLURL,
			Prerelease: r.Prerelease,
			Newer:      cmp > 0,
			Assets:     assets,
		}
		if best == nil {
			best = info
		} else if c, _ := CompareSemver(info.Tag, best.Tag); c > 0 {
			best = info
		}
	}
	if best == nil {
		return nil, errors.New("no valid release found")
	}
	return best, nil
}
