# Source files in Git

Keep code, tests, build recipes, and required assets in Git. Store release binaries in
GitHub Releases. Credentials, DPAPI vaults, browser profiles, logs, caches, and build output
belong outside tracked source.

Run the staged-index audit before committing:

```sh
go run ./cmd/webaifree-build audit
```

For local commit checks, run:

```sh
git config core.hooksPath .githooks
```

The pre-commit hook and GitHub Actions run the same Go audit (`cmd/webaifree-build/audit.go`).
It inspects staged Git blobs for:
- tracked ignored files, unmerged entries, and tracked symlinks;
- forbidden legacy Node.js / Playwright / WebView2 / npm packaging artifacts;
- missing core source files and assets;
- oversized blobs (>32 MiB) or duplicate non-empty blobs;
- recognized credential and secret formats.

GitHub Actions also runs SHA-256-verified Gitleaks across full Git history with redacted output.
