#!/usr/bin/env bash
#
# WHAT THIS REPOSITORY SHIPS, derived from the repository.
#
# Both workflows read their matrices from here, and neither carries a list of
# modules or images. That is the point: this inventory went from five images to
# thirteen while the release procedure stood still, and the one document that
# listed them was already missing one (egress-proxy). A matrix you have to
# remember to edit is a matrix that silently stops covering things.
#
# Discovery rules:
#   images  — every directory that ships one: it has a Dockerfile of its OWN, or
#             it is a Go module and is built by the SHARED recipe at
#             .github/docker/go-module.Dockerfile. Nine components were served by
#             byte-identical copies of that file, which is nine places for a
#             base-image bump to be applied in eight of.
#
#             An own Dockerfile always wins, so a component needing something
#             different declares it by putting one in its directory — manager,
#             egress-proxy and runtime-claude are examples.
#
#             A directory that builds MORE THAN ONE image says so with variants:
#             `Dockerfile.<variant>` files, each its own image named
#             `<component>-<variant>`, built from the same directory as context.
#             A directory with variants has no image of the bare component name and
#             no shared-recipe image, and a directory holding both a `Dockerfile`
#             and a variant is refused. `Dockerfile.<variant>.dockerignore` is
#             BuildKit's per-Dockerfile ignore file, never a variant.
#
#               platform/console   -> console-backend, console-frontend
#
#             Every entry also carries `unit`, its directory's SonarCloud project.
#             One Go module is ONE analysis, so the variants share the bare
#             component name (platform/console -> `console`, the project that
#             predates the split) and a context therefore has one unit however
#             many images it builds. Without a variant, unit equals component.
#
#             The component is derived from its PATH: <group>/<leaf>, where a
#             PLURAL group names a kind of component and contributes its singular
#             as a prefix, and a singular group is a namespace and contributes
#             nothing.
#
#               signals/cron       -> signal-cron        -> agentops-signal-cron
#               channels/telegram  -> channel-telegram   -> agentops-channel-telegram
#               runtimes/claude    -> runtime-claude     -> agentops-runtime-claude
#               gateways/telegram  -> gateway-telegram   -> agentops-gateway-telegram
#               platform/manager   -> manager            -> agentops-manager
#
#             The name is therefore never repeated: the directory says the kind
#             once, and the image name says it once, and neither is written
#             down twice. Renaming a directory renames a published image, so
#             the derivation is asserted unique below.
#   modules — every go.mod. The envtest suite belongs to platform/manager, and
#             the `operator` job in ci.yml names that module so it is tested
#             once, with assets.
#
# The one thing that cannot be derived is PLATFORMS, so it is declared, once,
# below — and the release asserts what it actually pushed against that
# declaration, as EQUALITY. Today every component builds both architectures and
# the exception map is empty.
set -euo pipefail

cd "$(dirname "$0")/.."

# Components that genuinely cannot be built for every architecture. EMPTY, and
# earning it: `runtime-claude` sat here on the strength of a note in CLAUDE.md
# saying its upstream was amd64-only. Building it settled that —
#
#   docker buildx build --platform linux/arm64 ./runtime-claude/   # succeeds
#   docker run --platform linux/arm64 … claude --version
#   arch: aarch64 / v22.23.2 / 2.1.239 (Claude Code)
#
# — so the constraint was the hand-run `--platform linux/amd64` in the build
# command, not the vendor. Nothing goes in this map on the strength of how an
# image has been built before: the declaration says what the image CAN do, and
# that is established by building it.
declare -A SINGLE_ARCH=()

DEFAULT_PLATFORMS="linux/amd64,linux/arm64"

platforms_for() {
  local component="$1"
  echo "${SINGLE_ARCH[$component]:-$DEFAULT_PLATFORMS}"
}

# component_for derives a component name from a directory PATH.
#
# A group whose name is PLURAL names a kind of component and lends its singular
# to every member; a group whose name is singular is a namespace and lends
# nothing. That is the whole rule, and it reproduces every name this repository
# has ever published except the one this change renames on purpose.
component_for() {
  local dir="${1#./}"
  local group="${dir%%/*}" leaf="${dir#*/}"
  case "$group" in
    *s) echo "${group%s}-${leaf}" ;;
    *)  echo "$leaf" ;;
  esac
}

SHARED_DOCKERFILE="./.github/docker/go-module.Dockerfile"

images() {
  local out=()
  local dirs
  # A directory ships an image if it has a Dockerfile or a go.mod. The union is
  # taken here so neither list has to restate the other, and the CONTEXT is the
  # directory in both cases — the shared recipe is reached with `-f`, so nothing
  # ever copies across a component boundary.
  # `test/` is EXCLUDED, explicitly. The stub runtime and the fake Bot API
  # under it carry a Dockerfile and a go.mod because they run in a cluster
  # during the system pack — and the union above would otherwise publish
  # `agentops-stubruntime` on the next release tag and hand every matrix two
  # more components. The exclusion is asserted by a test, not trusted.
  # `lib/` is EXCLUDED the same way: the shared library modules are consumed
  # by the components, never shipped as images of their own.
  # `.pi/` is a session's scratch directory, never a component.
  dirs="$( { find . -name Dockerfile -not -path '*/node_modules/*' -not -path './.github/*' -not -path './.pi/*' -not -path './test/*' -not -path './lib/*' -printf '%h\n'
             find . -name 'Dockerfile.*' -not -name '*.dockerignore' -not -path '*/node_modules/*' -not -path './.github/*' -not -path './.pi/*' -not -path './test/*' -not -path './lib/*' -printf '%h\n'
             find . -name go.mod    -not -path '*/node_modules/*' -not -path './.pi/*' -not -path './test/*' -not -path './lib/*' -mindepth 2 -printf '%h\n'
           } | sed 's|^\./|./|' | sort -u )"
  while IFS= read -r dir; do
    [ -n "$dir" ] || continue
    local component context dockerfile variants=() v
    component="$(component_for "$dir")"
    context="$dir"
    for v in "$dir"/Dockerfile.*; do
      [ -f "$v" ] || continue
      case "$v" in *.dockerignore) continue ;; esac
      variants+=("$v")
    done
    if [ "${#variants[@]}" -gt 0 ]; then
      if [ -f "$dir/Dockerfile" ]; then
        echo "components.sh: $dir has a Dockerfile and Dockerfile.<variant> files; choose one" >&2
        exit 1
      fi
      for v in "${variants[@]}"; do
        out+=("$(jq -nc --arg c "$component-${v##*/Dockerfile.}" --arg ctx "$context" --arg df "$v" \
          --arg p "$(platforms_for "$component-${v##*/Dockerfile.}")" --arg u "$component" \
          '{component:$c, unit:$u, context:$ctx, dockerfile:$df, platforms:$p}')")
      done
      continue
    fi
    dockerfile="$dir/Dockerfile"
    [ -f "$dockerfile" ] || dockerfile="$SHARED_DOCKERFILE"
    out+=("$(jq -nc --arg c "$component" --arg ctx "$context" --arg df "$dockerfile" \
      --arg p "$(platforms_for "$component")" \
      '{component:$c, unit:$c, context:$ctx, dockerfile:$df, platforms:$p}')")
  done <<< "$dirs"
  # UNIQUE, asserted rather than assumed. A flat directory name was unique by
  # construction; a derived one is not — two groups could produce one component
  # name, and the release workflow matches a tag against exactly this list.
  local names dupes
  names="$(printf '%s\n' "${out[@]}" | jq -r .component | sort)"
  dupes="$(printf '%s\n' "$names" | uniq -d)"
  if [ -n "$dupes" ]; then
    echo "components.sh: two components derive one name: $dupes" >&2
    exit 1
  fi
  printf '%s\n' "${out[@]}" | jq -sc .
}

modules() {
  # test/ is excluded here too: its modules are built by the system pack and the
  # conformance suite, never by the per-module CI matrix.
  find . -name go.mod -not -path '*/node_modules/*' -not -path './.pi/*' -not -path './test/*' -mindepth 2 \
    | sed 's|/go.mod$||; s|^\./||' | sort | jq -Rsc 'split("\n") | map(select(length > 0))'
}

sonar_name() {
  # The SonarCloud unit name for a module. A component that publishes an image
  # is named by sonar-scan's own components.sh lookup, so this answers empty
  # for it and the action's guard still applies. A lib/ module publishes no
  # image and is named by its path, `lib/cqrs` -> `lib-cqrs`.
  local dir="${1#./}"
  local component
  component=$(images | jq -r --arg c "./$dir" '.[] | select(.context == $c) | .unit' | sort -u)
  if [ -n "$component" ]; then
    echo ""
  else
    echo "${dir//\//-}"
  fi
}

sonar_names() {
  # Every lib module's SonarCloud name at once, computing images() once. A
  # component that publishes an image is skipped — sonar-scan names it itself.
  local ctx dir
  ctx=$(images | jq -r '[.[].context]')
  for dir in "$@"; do
    dir="${dir#./}"
    if ! printf '%s' "$ctx" | jq -e --arg c "./$dir" 'index($c) != null' >/dev/null; then
      echo "${dir//\//-}"
    fi
  done
}

case "${1:-}" in
  images)    images ;;
  modules)   modules ;;
  platforms) platforms_for "${2:?usage: components.sh platforms <component>}" ;;
  sonar-name) sonar_name "${2:?usage: components.sh sonar-name <module>}" ;;
  sonar-names) shift; sonar_names "$@" ;;
  *) echo "usage: $0 {images|modules|platforms <component>|sonar-name <module>|sonar-names <module>...}" >&2; exit 2 ;;
esac
