BUILD_FLAGS := -tags pebbledb -trimpath -ldflags '-w -s'

build:
	go build $(BUILD_FLAGS) -o build/cosmos-pruner .

install:
	go install $(BUILD_FLAGS) .

test:
	go test -tags pebbledb ./...

clean:
	rm -rf build

.PHONY: build install test clean
