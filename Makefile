BINARY := macup
INSTALL_DIR := $(HOME)/.local/bin
BACKUP_DIR := $(HOME)/.local/share/macup
COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
BUILD_DATE := $(shell git show -s --format=%cd --date=short HEAD 2>/dev/null || date -u +%Y-%m-%d)
LDFLAGS := -s -w -buildid= -X github.com/HMarzban/macup/internal/config.Commit=$(COMMIT) -X github.com/HMarzban/macup/internal/config.BuildDate=$(BUILD_DATE)

.PHONY: build test vet fmt fmt-check loc-check scripts-check install clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o bin/$(BINARY) ./cmd/macup

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

fmt-check:
	@unformatted=$$(gofmt -l cmd internal); \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted Go files (run 'make fmt'):"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

loc-check:
	@bad=0; for f in cmd/macup/*.go internal/*/*.go; do n=$$(wc -l < "$$f"); if [ "$$n" -ge 1000 ]; then echo "LOC CAP BREACHED: $$f ($$n lines)"; bad=1; fi; done; exit $$bad

# node --check and bash -n read only their first file, so loop.
scripts-check:
	@bad=0; \
	for f in $$(find docs -name '*.js'); do node --check "$$f" || bad=1; done; \
	for f in $$(find docs -name '*.sh'); do bash -n "$$f" || bad=1; done; \
	exit $$bad

install: build
	@mkdir -p "$(INSTALL_DIR)" "$(BACKUP_DIR)"
	@if [ -f "$(INSTALL_DIR)/$(BINARY)" ] && head -c 2 "$(INSTALL_DIR)/$(BINARY)" | grep -q '#!'; then \
		cp "$(INSTALL_DIR)/$(BINARY)" "$(BACKUP_DIR)/macup.bak-v3-$$(date +%Y%m%d-%H%M%S)"; \
	fi
	cp bin/$(BINARY) "$(INSTALL_DIR)/$(BINARY).tmp"
	chmod 755 "$(INSTALL_DIR)/$(BINARY).tmp"
	mv -f "$(INSTALL_DIR)/$(BINARY).tmp" "$(INSTALL_DIR)/$(BINARY)"
	@echo "Installed $(BINARY) to $(INSTALL_DIR)/$(BINARY)"

clean:
	rm -rf bin
