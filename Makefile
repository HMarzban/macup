BINARY := macup
INSTALL_DIR := $(HOME)/.local/bin
BACKUP_DIR := $(HOME)/.local/share/macup
COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
BUILD_DATE := $(shell git show -s --format=%cd --date=short HEAD 2>/dev/null || date -u +%Y-%m-%d)
LDFLAGS := -s -w -buildid= -X github.com/HMarzban/macup/internal/config.Commit=$(COMMIT) -X github.com/HMarzban/macup/internal/config.BuildDate=$(BUILD_DATE)

.PHONY: build test vet fmt fmt-check install clean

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
