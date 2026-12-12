SQLCIPHER := $(shell brew --prefix sqlcipher)
export CGO_ENABLED := 1
export CGO_CFLAGS := -I$(SQLCIPHER)/include/sqlcipher -DSQLITE_HAS_CODEC
# build/shim/libsqlite3.dylib -> SQLCipher, so the driver's -lsqlite3 can only
# ever resolve to SQLCipher (never Homebrew's plain sqlite).
SHIM := $(CURDIR)/build/shim
export CGO_LDFLAGS := -L$(SHIM) -L$(SQLCIPHER)/lib -lsqlcipher
TAGS := libsqlite3 sqlite_fts5
PREFIX ?= $(HOME)/.local/bin

.PHONY: build test install vet shim
shim:
	@mkdir -p $(SHIM) && ln -sf $(SQLCIPHER)/lib/libsqlcipher.dylib $(SHIM)/libsqlite3.dylib
build: shim
	go build -tags "$(TAGS)" -o wawow ./cmd/wawow
test: shim
	go test -tags "$(TAGS)" -race ./...
vet: shim
	go vet -tags "$(TAGS)" ./...
install: build
	mkdir -p $(PREFIX) && install -m 0755 wawow $(PREFIX)/wawow && echo "installed $(PREFIX)/wawow"
