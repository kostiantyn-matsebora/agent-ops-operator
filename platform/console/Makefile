# Local development for the console.
#
# The legacy single binary embeds the SPA only with `-tags embedui`, which needs
# ui/dist: `make ui` produces it. `make dev-build` omits the tag and serves the
# SPA from disk instead. A plain `go build ./...` needs neither.

UI := ui
DIST := $(UI)/dist

.PHONY: ui
ui: ## build the SPA into ui/dist (what go:embed needs)
	cd $(UI) && npm install && npm run build

.PHONY: build
build: $(DIST) ## build the console binary with the SPA embedded
	go build -tags embedui -o bin/console .

$(DIST):
	$(MAKE) ui

.PHONY: dev-build
dev-build: ## build without embedding; serves ui/dist (or $UI_DIR) from disk
	go build -o bin/console-dev .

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
