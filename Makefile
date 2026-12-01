VERSION ?= dev

.PHONY: build check fmt

build:
	go build -ldflags "-X main.version=$(VERSION)" -o bin/cli-agent ./cmd/cli-agent

check:
	go vet ./...
	go test ./...
	@if [ -f shell/test/run.zsh ]; then zsh shell/test/run.zsh; fi
	zsh shell/test/startup.zsh

fmt:
	gofmt -w .
