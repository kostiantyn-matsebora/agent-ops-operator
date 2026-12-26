# Local development for the console.
#
# The backend (cmd/backend) embeds no SPA. The frontend server
# (internal/webserve, task 6) embeds it only with `-tags embedui`, which needs
# the built bundle: `make ui` produces it. A plain `go build ./...` needs neither.

UI := ui
DIST := $(UI)/dist

.PHONY: ui
ui: ## build the SPA into ui/dist (what go:embed needs)
	cd $(UI) && npm install && npm run build

.PHONY: build
build: ## build the console backend binary
	go build -o bin/console-backend ./cmd/backend

$(DIST):
	$(MAKE) ui

.PHONY: dev-build
dev-build: build ## alias of build: the backend never embeds the SPA

.PHONY: test
test: ## Go tests + the frontend suite
	go test ./...
	cd $(UI) && npm test

.PHONY: fmt
fmt:
	gofmt -w .

.PHONY: clean
clean:
	rm -rf bin $(DIST)
