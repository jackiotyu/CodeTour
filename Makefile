.PHONY: web-install web-build web-test build test vet check clean

BINARY := codetour

web-install:
	cd web && npm install

web-build:
	cd web && npm run build

web-test:
	cd web && npm run test

build:
	go build -o $(BINARY) ./cmd/codetour

test:
	go test -v ./...

vet:
	go vet ./...

check: web-test web-build vet test build

clean:
	rm -f $(BINARY)
	rm -rf .codetour/
