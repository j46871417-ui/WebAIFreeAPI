//go:build !windows

package netproxy

import "os"

// ReadSystemProxy inspects standard POSIX proxy environment variables.
func ReadSystemProxy() SysProxyConfig {
	proxy := firstNonEmpty(
		os.Getenv("HTTPS_PROXY"),
		os.Getenv("https_proxy"),
		os.Getenv("HTTP_PROXY"),
		os.Getenv("http_proxy"),
		os.Getenv("ALL_PROXY"),
		os.Getenv("all_proxy"),
	)
	noProxy := firstNonEmpty(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"))
	cfg := SysProxyConfig{
		ProxyEnable:   proxy != "",
		ProxyServer:   proxy,
		ProxyOverride: noProxy,
	}
	return cfg.normalize()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
