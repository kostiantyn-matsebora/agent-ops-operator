# Local development for the console.
#
# The backend (cmd/backend) embeds no SPA. The frontend is nginx over the static
# bundle (Dockerfile.frontend, nginx.conf) and holds no Go: `make ui` builds the
# bundle into ui/shell/dist.

UI := ui/shell
DIST := $(UI)/dist

.PHONY: ui
ui: ## build the shell (npm workspace root: this directory) into ui/shell/dist
	npm ci && npm run build

.PHONY: build
build: ## build the console backend binary
	go build -o bin/console-backend ./cmd/backend

.PHONY: dev-build
dev-build: build ## alias of build: the backend never embeds the SPA

.PHONY: test
test: ## Go tests + the frontend suite
	go test ./...
	npm test

.PHONY: fmt
fmt:
	gofmt -w .

.PHONY: clean
clean:
	rm -rf bin $(DIST)
