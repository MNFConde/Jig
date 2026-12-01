.PHONY: check check-go check-web

check: check-go check-web

check-go:
	@files="$$(gofmt -l cmd)" && test -z "$$files" || { printf 'Run gofmt on:\n%s\n' "$$files"; exit 1; }
	go vet ./...
	go test ./...

check-web:
	pnpm --dir web run check
