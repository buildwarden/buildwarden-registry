.PHONY: test check compile

test:
	go vet ./...
	go test ./...

# Every entry under drivers/ is valid and in the file its content names.
check:
	go run ./cmd/registry check

# The files a client reads, in dist/.
compile:
	go run ./cmd/registry compile -out dist
