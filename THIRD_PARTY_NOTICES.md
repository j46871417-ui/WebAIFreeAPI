# Third-Party Notices

`WebAIFreeAPI v2` uses the following third-party open-source Go modules with zero transitive dependencies:

1. **purego** (`github.com/ebitengine/purego` v0.10.0) — Apache License 2.0
   Copyright the Ebitengine authors. Used on macOS and Linux portable builds to call
   system AppKit and GTK 3 APIs without CGO.

2. **wazero** (`github.com/tetratelabs/wazero` v1.9.0) — Apache License 2.0
   Copyright the wazero authors. Used as a pure-Go WebAssembly runtime (zero CGO) for
   solving DeepSeek `DeepSeekHashV1` Proof-of-Work challenges.

License texts for both modules are included alongside portable release archives.
