VERSION ?= dev

.PHONY: build check e2e e2e-real fmt

build:
	go build -ldflags "-X main.version=$(VERSION)" -o bin/cli-agent ./cmd/cli-agent

check:
	go vet ./...
	go test ./...
	@if [ -f shell/test/run.zsh ]; then zsh shell/test/run.zsh; fi
	@if command -v "$${T_BASH:-bash}" >/dev/null 2>&1 && "$${T_BASH:-bash}" -c '(( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) ))'; then zsh shell/test/run-bash.zsh; fi
	zsh shell/test/startup.zsh
	zsh test/e2e/run.zsh

# The app end to end with a fake claude (also part of check).
e2e:
	zsh test/e2e/run.zsh

# Smoke test against the real Claude Code: uses your login and a little quota.
e2e-real:
	zsh test/e2e/real.zsh

fmt:
	gofmt -w .
