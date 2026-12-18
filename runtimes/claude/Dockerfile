# agentops claude agent runtime — the SDK-only AgentRuntime image, the
# chart's default-eligible bundle.
# docker buildx build --platform linux/amd64,linux/arm64 \
#   --build-context runtimehost=runtimes/host/node \
#   -t ghcr.io/kostiantyn-matsebora/agentops-runtime-claude:<tag> ./runtimes/claude/
#
# The run API this image serves comes from the shared runtime-host library,
# which is not published and sits outside this build context: it is passed in
# as the NAMED context `runtimehost` (the path is relative to where the command
# runs, the repository root), and the build fails without it.
#
# PUBLISHED BY TAG, never by hand: `runtime-claude-v<semver>` runs .github/workflows/release.yml,
# which refuses a tag already in the registry and asserts the pushed manifest's
# architectures against the declaration in .github/components.sh. The command above
# builds locally; it does not publish.
#
# `runtimes/claude-cli/` carries today's one-CLI-spawn-per-unit shape as its
# own component and its own image (`agentops-runtime-claude-cli`), off by
# default — see openspec/changes/claude-runtime-sdk/design.md for why this is
# two components, not one image with a driver switch.
FROM node:22-bookworm-slim
LABEL org.opencontainers.image.source=https://github.com/kostiantyn-matsebora/agent-ops-operator

# THE APT LAYER IS REBUILT ONCE A DAY, AND `apt-get upgrade -y` IS WHAT THAT
# REBUILD BUYS. CI's build cache keys this RUN layer on its instruction text
# plus the build arguments it reads, so an unchanged instruction reuses
# whatever it resolved to on an earlier build even after a CVE is published
# against a package pulled in here. Twice now: libexpat1 (CVE-2026-56408, via
# git/curl/jq) failed two straight scans on a cached 2.5.0-1+deb12u2 while a
# fresh install already resolved deb12u3; then libssh2 (CVE-2026-7598,
# CVE-2026-58050) on a layer cached BEFORE deb12u1 existed -- and by then the
# upgrade line was already here, so it patched nothing: a cached layer runs
# no command. `APT_REFRESH` is the date, passed by `ci.yml` and
# `build-image.yml`, and reading it below is what makes the key change daily.
# Removing either half silently reopens the trap the next time any package
# here gets a security fix, and the release path shares the same cache scope,
# so a stale layer would reach a PUBLISHED image.
ARG APT_REFRESH=unset
RUN echo "apt refresh: ${APT_REFRESH}" && \
    apt-get update -qq && \
    apt-get upgrade -y -qq && \
    apt-get install -y -qq --no-install-recommends \
      git openssh-client curl jq ca-certificates procps && \
    rm -rf /var/lib/apt/lists/*

# NO kubectl, and no other domain tooling. This image is a VENDOR runtime: it
# checks out a repo and runs claude-code. What an agent may reach is wiring —
# MCPConfig + MCPToolset bound by a Pipeline — so a Kubernetes CLI here would be
# the same category error as bundling an MCP server. Need one? Derive an image
# (three lines, and its own version pin becomes yours to own against your
# cluster, same as this one) and point AgentRuntime.spec.image at it; see README.
WORKDIR /srv
COPY package.json package-lock.json /srv/
# `npm ci` from the lockfile: @anthropic-ai/claude-agent-sdk bundles the SAME
# Claude Code binary runtimes/claude-cli spawns, delivered as a per-platform
# OPTIONAL dependency (`@anthropic-ai/claude-agent-sdk-linux-x64` /
# `-linux-arm64`, npm resolving the one matching buildx's own build arch) —
# NEVER `--omit=optional`: that drops the matching platform package silently,
# leaving a session with no binary to run. Verified directly against this
# lockfile: a plain `npm ci --ignore-scripts` places a working `claude` ELF
# executable inside the matching platform package on its own, with no
# postinstall download step — unlike runtimes/claude-cli's global
# `@anthropic-ai/claude-code` install, which needs its own installer run
# after. The SDK's three peer dependencies (`@anthropic-ai/sdk`,
# `@modelcontextprotocol/sdk`, `zod`) are resolved and pinned into the
# lockfile by npm's own peer-dependency auto-install — nothing hand-added
# here.
#
# PINNED, not @latest (docker:S8543) -- an EXPLICIT, hand-bumped version;
# check `npm view @anthropic-ai/claude-agent-sdk version` before bumping, and
# re-verify against a Trivy scan of the built image afterward.
#
# THE SDK'S OWN PIN IS NOT ENOUGH FOR THE BASE IMAGE'S BUNDLED npm:
# node:22-bookworm-slim ships an npm whose own global node_modules carries
# old `brace-expansion`, `undici`, `tar` and `ip-address` — the same fix
# runtimes/copilot applies, and the one runtimes/claude-cli's own Dockerfile
# still carries for its global claude-code install. There is no npm release
# yet that clears the scan on its own, so each vendored package below is
# overwritten in place with a same-major bump that satisfies npm's own range
# on it (minimatch wants brace-expansion ^5.0.5, node-gyp wants undici
# ^6.25.0, node-gyp/pacote/libnpmdiff want tar ^7.4.3 or newer, socks wants
# ip-address ^10.1.1) -- `npm pack` pulls the fixed tarball straight from the
# registry, no extra file to commit. Re-check each range before ever bumping
# npm past this pin, since a new npm version may resolve a different
# transitive version, and re-verify against a Trivy scan that the CVE each
# entry exists for stays fixed.
RUN npm install -g --ignore-scripts npm@12.0.2 && \
    npm ci --omit=dev --no-audit --no-fund --ignore-scripts && \
    NPM_ROOT="$(npm root -g)/npm/node_modules" && \
    cd /tmp && \
    for entry in brace-expansion@5.0.12 undici@6.29.1 ip-address@10.7.2 tar@8.1.3; do \
      pkg="$(echo "$entry" | cut -d@ -f1)" && \
      tgz="$(npm pack --silent "$entry")" && \
      rm -rf "$NPM_ROOT/$pkg" && tar xzf "$tgz" && mv package "$NPM_ROOT/$pkg" && \
      rm -f "$tgz"; \
    done && \
    npm cache clean --force
# The runtime-host library, installed where `require('agentops-runtime-host')`
# finds it. Only the files it runs from: its tests and package-lock stay out.
COPY --from=runtimehost package.json index.js trim.js /srv/node_modules/agentops-runtime-host/
COPY runtime.js tools.js spin.js report.js /srv/

ENV HOME=/data/context
USER node
CMD ["node", "/srv/runtime.js"]
