# TEST IMAGE — the stub runtime. Built by the system pack and imported into its
# cluster under a name that says what it is: agentops-test-stub-runtime.
# Published by no release tag (.github/components.sh excludes test/), referenced
# by no chart default and no sample. If you see it in a real deployment,
# something is wrong.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS TARGETARCH
# The runtime-host library is a local module (`replace` in go.mod), taken as the
# NAMED context `runtimehostgo` and placed where the replace path resolves.
COPY --from=runtimehostgo . /build/runtimes/host/go
WORKDIR /build/test/stubruntime
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -o /out/app .

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/app /app
USER 65532:65532
ENTRYPOINT ["/app"]
