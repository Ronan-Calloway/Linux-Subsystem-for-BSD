BINARY_HOST := bin/bsdctl
BINARY_GUEST := bin/bsd-guest-agent
LDFLAGS := -s -w

.PHONY: all build-host build-guest test install clean

all: build-host build-guest

build-host:
	@mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY_HOST) ./cmd/bsdctl

build-guest:
	@mkdir -p bin
	CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY_GUEST) ./cmd/bsd-guest-agent

test:
	go vet ./...
	go test -v ./...

install: all
	install -d $(HOME)/.local/bin $(HOME)/.local/share/bsdctl
	install -m 0755 $(BINARY_HOST) $(HOME)/.local/bin/bsdctl
	install -m 0755 $(BINARY_GUEST) $(HOME)/.local/share/bsdctl/bsd-guest-agent

clean:
	rm -rf bin/
