# The system pack's manager image built against the WORKING TREE's lib/ modules.
#
# platform/manager/Dockerfile builds from the manager's own directory, so it
# resolves lib/cqrs-command and its siblings at the version go.mod pins — the
# published tag. A change that adds to those libraries and has not yet been
# released (their tag, then the manager's go.mod bump) therefore cannot be built
# into an image by it. This file is the pack-only answer: the build context is
# the repository root, and every lib module is replaced by its directory, the
# way go.work does for a local `go build`. It is opt-in (SYSTEM_MANAGER_LOCAL_LIBS=1,
# images.go) and never published — the release path is the manager's own Dockerfile.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS TARGETARCH
ARG GOCOVER=""
WORKDIR /src
COPY lib/ lib/
COPY platform/manager/ platform/manager/
WORKDIR /src/platform/manager
RUN set -e; for d in /src/lib/*/; do \
      go mod edit -replace "github.com/kostiantyn-matsebora/agent-ops-operator/lib/$(basename "$d")=../../lib/$(basename "$d")"; \
    done; \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} GOFLAGS=-mod=mod \
    go build ${GOCOVER:+-cover -covermode=atomic} -o /out/manager ./cmd/manager

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/manager /manager
USER 65532:65532
ENTRYPOINT ["/manager"]
