# ONE SPELLING OF EACH COMMAND. CI, the skills and the role agents call these
# targets, so a gate has one definition (manager-modulith design D11). Run from
# platform/manager, or `make -C platform/manager <target>` from the root.
#
#   make test     build, vet and the whole suite. The envtest tier needs
#                 KUBEBUILDER_ASSETS (build-test.md says how to provision it)
#   make lint     the Go gate (.golangci.yml) on the lines this branch adds,
#                 judged against BASE (default origin/master, which must exist
#                 locally: `git fetch origin master` on a fresh clone)
#   make layers   the import check and the size check. Both read a baseline
#                 while the branch moves the manager into its modules, and
#                 the last task of that change deletes it
#
# `lint` adds no linter of its own. It is the gate CI runs through
# .github/actions/go-lint, with the same ratchet.

REPO          := $(abspath ../..)
SCRIPTS       := $(REPO)/.github/scripts
BASE          ?= origin/master
GOLANGCI_LINT_VERSION ?= v2.16.0
GOBIN_DIR     := $(shell go env GOPATH)/bin

.PHONY: test lint layers layers-imports layers-size

test:
	go build ./...
	go vet ./...
	go test -count=1 ./...

# Installs the gate only when it is missing, as the go-lint action does.
lint:
	@command -v golangci-lint >/dev/null 2>&1 || [ -x "$(GOBIN_DIR)/golangci-lint" ] \
	  || go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	PATH="$$PATH:$(GOBIN_DIR)" golangci-lint run --config $(REPO)/.golangci.yml \
	  --new-from-merge-base=$(BASE) ./...

layers: layers-size layers-imports

# The cheap check first: it reads files and needs no toolchain.
layers-size:
	python3 $(SCRIPTS)/size-check.py --baseline size-baseline.json

layers-imports:
	python3 $(SCRIPTS)/layering-check.py --baseline layering-baseline.json
