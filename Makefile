BINARY := bin/agentledger
PKG    := ./cmd/agentledger

.PHONY: all build test vet fmt install demo demo-serve clean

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

# End-to-end smoke run in a throwaway state directory. Exercises every command,
# then proves that verification actually catches a tampered ledger.
demo: build
	@set -e; \
	d=$$(mktemp -d); \
	export AGENTLEDGER_HOME=$$d; \
	echo "== init =="; \
	$(BINARY) init --agent demo-agent --chain hedera:testnet:0.0.1234; \
	echo; echo "== revenue =="; \
	$(BINARY) revenue --amount 12.50 --category payment.in \
	  --ref "https://hashscan.io/testnet/transaction/0.0.1234@1700000000.000000000"; \
	echo; echo "== metered LLM call =="; \
	$(BINARY) meter --model claude-sonnet-4-5 --in 1200 --out 400 --category llm.tokens; \
	echo; echo "== metered command =="; \
	$(BINARY) meter --cost 0.15 --category tool.call -- sh -c 'echo "  (a real subprocess ran)"'; \
	echo; echo "== totals =="; \
	$(BINARY) totals; \
	echo; echo "== anchor =="; \
	$(BINARY) anchor; \
	echo; echo "== verify receipt =="; \
	$(BINARY) verify --receipt $$d/anchor.json; \
	echo; echo "== inclusion proof for entry 1 =="; \
	$(BINARY) prove --seq 1; \
	echo; echo "== export =="; \
	$(BINARY) export --out $$d/pnl.json; \
	echo; echo "== verify export =="; \
	$(BINARY) verify --in $$d/pnl.json; \
	echo; echo "== tamper detection =="; \
	python3 -c "import json,sys; p='$$d/pnl.json'; d=json.load(open(p)); \
d['entries'][0]['amount_micros']=999000000; json.dump(d,open(p,'w'))"; \
	if $(BINARY) verify --in $$d/pnl.json 2>&1; then \
	  echo "FAIL: tampered export passed verification"; exit 1; \
	else \
	  echo "  (tampered export correctly rejected)"; \
	fi; \
	echo; echo "== demo OK =="; \
	rm -rf $$d

# Serve the demo ledger in the foreground for poking at the viewer.
demo-serve: build
	@d=$$(mktemp -d); \
	export AGENTLEDGER_HOME=$$d; \
	$(BINARY) init --agent demo-agent --chain hedera:testnet:0.0.1234 >/dev/null; \
	$(BINARY) revenue --amount 12.50 --category payment.in >/dev/null; \
	$(BINARY) meter --model claude-sonnet-4-5 --in 1200 --out 400 --category llm.tokens >/dev/null; \
	$(BINARY) meter --cost 0.15 --category tool.call -- true >/dev/null; \
	echo "state: $$d"; \
	$(BINARY) serve --addr 127.0.0.1:8080

clean:
	rm -rf bin
