.PHONY: check check-go check-web check-coverage check-branch-coverage package

TARGET_ARCH ?= amd64
PACKAGE_DIR ?= dist
PNPM ?= pnpm
BUSINESS_PACKAGE_PATTERNS ?= ./core/... ./host/... ./command/... ./cmd/jig/... ./cmd/jig-host/... ./modeladapter/... ./session/... ./workflow/... ./tui/... ./web/...

check: check-go check-web

check-go:
	@files="$$(gofmt -l cmd command config core host modeladapter session workflow tools tui web tests)" && test -z "$$files" || { printf 'Run gofmt on:\n%s\n' "$$files"; exit 1; }
	go vet ./...
	go test ./...

check-web:
	$(PNPM) --dir web run check

check-coverage:
	@set -eu; \
		profile="$$(mktemp)"; \
		trap 'rm -f "$$profile"' EXIT; \
		cover_packages="$$(go list $(BUSINESS_PACKAGE_PATTERNS) | paste -sd, -)"; \
		go test -count=1 -coverpkg="$$cover_packages" -coverprofile="$$profile" ./...; \
		go tool cover -func="$$profile" | tail -1

check-branch-coverage:
	go run ./tools/branchcover --packages '$(BUSINESS_PACKAGE_PATTERNS)'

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
