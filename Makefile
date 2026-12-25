.PHONY: all build build-server build-client test lint fmt tidy clean docker-build install-client-desktop

BIN_DIR := bin
SERVER_BIN := $(BIN_DIR)/penguin-server
CLIENT_BIN := $(BIN_DIR)/penguin-client
INSTALL_BIN ?= /usr/local/bin/penguin-client
DESKTOP_DEST ?= /usr/share/applications/penguin-client.desktop

all: build

build: build-server build-client

build-server:
	mkdir -p $(BIN_DIR)
	go build -trimpath -o $(SERVER_BIN) ./cmd/server

build-client:
	mkdir -p $(BIN_DIR)
	go build -trimpath -o $(CLIENT_BIN) ./cmd/client

test:
	go vet ./...
	go test -race -count=1 ./...

lint:
	golangci-lint run ./...

fmt:
	golangci-lint fmt ./...

tidy:
	go mod tidy

docker-build:
	docker compose -f deploy/docker-compose.yml build

install-client-desktop: build-client
	sudo install -m 0755 $(CLIENT_BIN) $(INSTALL_BIN)
	sed "s|__EXEC_PATH__|$(INSTALL_BIN)|g" deploy/penguin-client.desktop.tmpl | sudo tee $(DESKTOP_DEST) > /dev/null
	sudo chmod 0644 $(DESKTOP_DEST)

clean:
	rm -rf $(BIN_DIR) coverage.out
