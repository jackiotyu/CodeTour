.PHONY: web-install web-build web-test web-typecheck build test vet check install-hooks clean

BINARY := codetour

web-install:
	cd web && npm install

web-build:
	cd web && npm run build

web-test:
	cd web && npm run test

web-typecheck:
	cd web && npm run typecheck

build:
	go build -o $(BINARY) ./cmd/codetour

test:
	go test -v ./...

vet:
	go vet ./...

check: web-test web-typecheck web-build vet test build

install-hooks:
	git config core.hooksPath .githooks

clean:
	rm -f $(BINARY)
	rm -rf .codetour/
