.PHONY: test check compile conformance

test:
	go vet ./...
	go test ./...

# Every entry under drivers/ is valid and in the file its content names.
check:
	go run ./cmd/registry check

# The files a client reads, in dist/.
compile:
	go run ./cmd/registry compile -out dist

# The driver-registry suite (conformance/) over the compiled files. dist/ is
# made afresh: the suite would take a file left there for one of the registry's.
conformance:
	rm -rf dist
	$(MAKE) compile
	go -C conformance/driver-registry tool bw-conformance-driver-registry run -target ../targets/compiled.toml
