BINARY := bin/agentledger
PKG    := ./cmd/agentledger

.PHONY: all build test vet fmt install demo clean

all: vet test build

build:
	@mkdir -p bin
	go build -o $(BINARY) $(PKG)
	@echo "built $(BINARY)"

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

install:
	go install $(PKG)

# End-to-end smoke run in a throwaway state directory.
demo: build
	@set -e; \
	d=$$(mktemp -d); \
	export AGENTLEDGER_HOME=$$d; \
	$(BINARY) init --agent demo-agent --chain hedera:testnet:0.0.1234; \
	$(BINARY) revenue --amount 12.50 --category payment.in --ref "0.0.1234@1700000000.000000000"; \
	$(BINARY) cost --amount 0.0042 --category llm.tokens --memo "inference call"; \
	$(BINARY) cost --amount 0.15 --category tool.call; \
	$(BINARY) totals; \
	$(BINARY) export --out $$d/pnl.json; \
	$(BINARY) verify --in $$d/pnl.json; \
	rm -rf $$d

clean:
	rm -rf bin
