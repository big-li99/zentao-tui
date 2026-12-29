BIN := zt
INSTALL_DIR := $(HOME)/.local/bin

.PHONY: build test install clean

build:
	go build -o bin/$(BIN) ./cmd/zt

test:
	go test -v -race ./...

install: build
	mkdir -p $(INSTALL_DIR)
	cp bin/$(BIN) $(INSTALL_DIR)/$(BIN)
	chmod 755 $(INSTALL_DIR)/$(BIN)
	ln -sf $(INSTALL_DIR)/$(BIN) $(INSTALL_DIR)/zentao-tui

clean:
	rm -rf bin/
