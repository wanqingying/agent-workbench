.PHONY: build test run install-opencode-plugin

build:
	go build -o bin/gocat ./cmd/gocat

test:
	go test ./... -count=1

run: build
	./bin/gocat serve memory

install-opencode-plugin:
	./scripts/install-opencode-plugin.sh
