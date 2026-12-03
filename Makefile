.PHONY: check check-go check-web package

TARGET_ARCH ?= amd64
PACKAGE_DIR ?= dist
PNPM ?= pnpm

check: check-go check-web

check-go:
	@files="$$(gofmt -l *.go cmd modeladapter session workflow tools tui web)" && test -z "$$files" || { printf 'Run gofmt on:\n%s\n' "$$files"; exit 1; }
	go vet ./...
	go test ./...

check-web:
	$(PNPM) --dir web run check

package:
	$(PNPM) --dir web install --frozen-lockfile
	$(PNPM) --dir web build
	mkdir -p "$(PACKAGE_DIR)"
	@set -eu; \
		stage="$$(mktemp -d)"; \
		archive_tmp="$$(mktemp "$(PACKAGE_DIR)/.jig-linux-$(TARGET_ARCH).XXXXXX")"; \
		trap 'rm -rf "$$stage"; rm -f "$$archive_tmp"' EXIT; \
		mkdir -p "$$stage/web"; \
		GOOS=linux GOARCH="$(TARGET_ARCH)" CGO_ENABLED=0 go build -trimpath -o "$$stage/jig" ./cmd/jig; \
		cp -R web/dist "$$stage/web/dist"; \
		test -s "$$stage/jig"; \
		test -s "$$stage/web/dist/index.html"; \
		diff -r web/dist "$$stage/web/dist"; \
		tar -czf "$$archive_tmp" -C "$$stage" jig web; \
		tar -tzf "$$archive_tmp" > "$$stage/archive.list"; \
		grep -Fx 'jig' "$$stage/archive.list" >/dev/null; \
		grep -Fx 'web/dist/index.html' "$$stage/archive.list" >/dev/null; \
		mv -f "$$archive_tmp" "$(PACKAGE_DIR)/jig-linux-$(TARGET_ARCH).tar.gz"; \
		rm -rf "$$stage"; \
		trap - EXIT
