BINARY ?= birdman

.PHONY: build test vet fmt lint clean

build:
	go build -o $(BINARY) .

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

lint: vet test

clean:
	rm -f $(BINARY) *.db
