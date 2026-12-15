## [19.0.1] — 2026-11-14

A security patch. Six images are rebuilt on current base images, with no
source change, so every published image passes the weekly vulnerability scan
again.

- `context-sync` 0.2.6, `egress-proxy` 0.2.7, `gateway-telegram` 0.7.1,
  `mcp-pulse` 0.1.1, `runtime-claude-cli` 0.1.1, `runtime-ollama` 0.1.4.
- Bundles `telegram` 0.6.1 and `pulse` 0.2.2, each shipping its rebuilt
  image, above.

### Security

- Go standard library CVE-2026-111943 (`crypto/x509`), fixed by building
  with Go 1.27.4. Affected `context-sync`, `egress-proxy`,
  `gateway-telegram` and `mcp-pulse`.
- Debian `apt` CVE-2026-109518, fixed in apt 2.6.2. Affected
  `egress-proxy`, `runtime-claude-cli` and `runtime-ollama`.
- Debian `libssl3` CVE-2026-84782, fixed in 3.0.22-1~deb12u2. Affected
  `runtime-claude-cli` and `runtime-ollama`.

### Fixed

- The weekly image scan picked a component's newest tag by version sort,
  which ranks a pre-release tag above its release. It judged
  `manager` 0.62.0-state-store.1, an image no chart ships, and failed on a
  finding `manager` 0.62.0 does not have. It now scans release tags only.

No values or CRDs change. Upgrade with `helm upgrade` as usual.
