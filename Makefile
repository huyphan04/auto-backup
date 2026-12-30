BINARY := auto-backup
GOOS ?= linux
GOARCH ?= amd64
LDFLAGS := -s -w

.PHONY: build test vet clean

build:
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) .

test:
	go test -v ./...

vet:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go vet ./...

clean:
	rm -f $(BINARY)
