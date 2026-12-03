# Engineering & Security Rules (`WebAIFreeAPI v2`)

1. **Zero external runtimes**: Never require or download Node.js, npm, Playwright, Patchright, Python, or WebView2 at build time or runtime.
2. **Loopback & peer isolation**:
   - The local Control server binds strictly to `127.0.0.1`, verifies `Host`, verifies the OS loopback socket owner (SID on Windows, UID on Linux/macOS), requires `Content-Type: application/json` on mutations, and requires a per-process 256-bit bearer control token passed over stdin (never CLI argv or env).
   - The AI API server binds to `127.0.0.1` by default; `BindAllInterfaces` is rejected unless a non-empty API key is configured.
3. **OS-vault secrets & redaction**: Store cookies, tokens, and API keys only in OS-protected vaults (Windows DPAPI, macOS Keychain, Linux Secret Service). Redact all secrets and user paths from logs and diagnostics.
4. **Browser profile isolation**: Interactive browser logins and CDP automation must use an application-owned profile directory under `%LOCALAPPDATA%\WebAIFreeAPI\profiles` (never the user's personal browser profile), using the user's compatible system browser via raw CDP without `Runtime.enable`.
5. **Honest status reporting**: Distinguish `Сессия сохранена (генерация не проверена)` from `Генерация подтверждена`; never report saved cookies as working generation.
6. **Non-destructive tests**: All tests run against loopback fixtures and isolated temp directories. Never mutate live user browser profiles, credentials, or system settings.
7. **Strict C# 5 for `.NET Framework 4.x`**: Native Windows UI (`src/*.cs`) and tests (`tests/native/*.cs`) compile with stock `csc.exe` (v4.0.30319) without NuGet or Roslyn extensions.
