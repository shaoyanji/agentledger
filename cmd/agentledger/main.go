package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shaoyanji/agentledger/pkg/anchor"
	"github.com/shaoyanji/agentledger/pkg/api"
	"github.com/shaoyanji/agentledger/pkg/chain"
	"github.com/shaoyanji/agentledger/pkg/export"
	"github.com/shaoyanji/agentledger/pkg/ledger"
	"github.com/shaoyanji/agentledger/pkg/meter"
	"github.com/shaoyanji/agentledger/pkg/sign"
)

const usage = `agentledger — verifiable books for autonomous agents

Usage:
  agentledger <command> [flags]

Commands:
  init      Create a ledger and an agent identity
  cost      Record money the agent spent
  revenue   Record money the agent earned
  totals    Print the running P&L
  meter     Run a command and record its cost, or price an LLM call
  export    Write a signed, portable ledger document
  verify    Verify a ledger document, a receipt, or the local ledger
  anchor    Publish the ledger's Merkle root and write a receipt
  prove     Print a Merkle inclusion proof for one entry
  serve     Serve the ledger over HTTP with a P&L viewer

Run "agentledger <command> -h" for command flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "init":
		err = cmdInit(args)
	case "cost":
		err = cmdRecord(args, ledger.KindCost)
	case "revenue":
		err = cmdRecord(args, ledger.KindRevenue)
	case "totals":
		err = cmdTotals(args)
	case "meter":
		err = cmdMeter(args)
	case "export":
		err = cmdExport(args)
	case "verify":
		err = cmdVerify(args)
	case "anchor":
		err = cmdAnchor(args)
	case "prove":
		err = cmdProve(args)
	case "serve":
		err = cmdServe(args)
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "agentledger: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentledger: %v\n", err)
		os.Exit(1)
	}
}

// stateDir resolves the directory holding the ledger and key.
func stateDir() string {
	if d := os.Getenv("AGENTLEDGER_HOME"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".agentledger"
	}
	return filepath.Join(home, ".agentledger")
}

func ledgerPath() string { return filepath.Join(stateDir(), "ledger.json") }
func keyPath() string    { return filepath.Join(stateDir(), "identity.key") }
func metaPath() string   { return filepath.Join(stateDir(), "agent.json") }

type agentMeta struct {
	Agent   string `json:"agent"`
	Chain   string `json:"chain"`
	Account string `json:"account"`
	Network string `json:"network"`
}

func loadMeta() (agentMeta, error) {
	var m agentMeta
	b, err := os.ReadFile(metaPath())
	if err != nil {
		return m, fmt.Errorf("no agent here; run \"agentledger init\" first (%w)", err)
	}
	return m, json.Unmarshal(b, &m)
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	agent := fs.String("agent", "agent", "agent name")
	chainSpec := fs.String("chain", "local:agent", "chain adapter spec: local:<account> or hedera:<network>:<account>")
	force := fs.Bool("force", false, "overwrite an existing identity")
	if err := fs.Parse(args); err != nil {
		return err
	}

	adapter, err := chain.ParseSpec(*chainSpec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(keyPath()); err == nil && !*force {
		return fmt.Errorf("identity already exists at %s (use -force to replace)", keyPath())
	}

	kp, err := sign.Generate()
	if err != nil {
		return err
	}
	if err := kp.Save(keyPath()); err != nil {
		return err
	}

	meta := agentMeta{
		Agent:   *agent,
		Chain:   adapter.Name(),
		Account: adapter.AccountID(),
		Network: *chainSpec,
	}
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(metaPath(), b, 0o600); err != nil {
		return err
	}

	fmt.Printf("initialised agent %q\n", meta.Agent)
	fmt.Printf("  ledger:   %s\n", ledgerPath())
	fmt.Printf("  identity: %s\n", keyPath())
	fmt.Printf("  pubkey:   %s\n", kp.PublicHex())
	fmt.Printf("  chain:    %s (%s)\n", meta.Chain, meta.Account)
	return nil
}

func cmdRecord(args []string, kind ledger.Kind) error {
	name := string(kind)
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	amount := fs.String("amount", "", "amount in whole units, e.g. 0.0042 or 12.50 (required)")
	category := fs.String("category", "", "category, e.g. llm.tokens, tool.call, payment.in")
	currency := fs.String("currency", "USD", "currency code")
	memo := fs.String("memo", "", "free-text memo")
	ref := fs.String("ref", "", "external reference such as a transaction id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *amount == "" {
		return errors.New("-amount is required")
	}
	micros, err := parseAmount(*amount)
	if err != nil {
		return err
	}
	if *category == "" {
		return errors.New("-category is required")
	}

	l, err := ledger.Open(ledgerPath())
	if err != nil {
		return err
	}
	e, err := l.Append(ledger.Entry{
		Kind:     kind,
		Amount:   micros,
		Currency: strings.ToUpper(*currency),
		Category: *category,
		Memo:     *memo,
		Ref:      *ref,
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s #%d  %s %s  %s  %s\n",
		e.Kind, e.Seq, formatMicros(e.Amount), e.Currency, e.Category, e.Hash[:12])
	return nil
}

func cmdTotals(args []string) error {
	fs := flag.NewFlagSet("totals", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	l, err := ledger.Open(ledgerPath())
	if err != nil {
		return err
	}
	totals := l.Totals()
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(totals)
	}
	if len(totals) == 0 {
		fmt.Println("ledger is empty")
		return nil
	}
	for _, t := range totals {
		fmt.Printf("%s  revenue %s  cost %s  net %s  (%d entries)\n",
			t.Currency, formatMicros(t.Revenue), formatMicros(t.Cost), formatMicros(t.Net), t.Entries)
	}
	return nil
}

// cmdMeter has two modes:
//
//	agentledger meter --model gpt-4o --in 1200 --out 400 --category llm.tokens
//	agentledger meter --cost 0.0042 --category tool.call -- <command...>
//
// The first prices an LLM call from token counts. The second runs a command,
// records its wall time and exit code, and bills it at --cost when given.
func cmdMeter(args []string) error {
	fs := flag.NewFlagSet("meter", flag.ExitOnError)
	model := fs.String("model", "", "model name to price with the built-in table")
	inTok := fs.Int64("in", 0, "input tokens (with --model)")
	outTok := fs.Int64("out", 0, "output tokens (with --model)")
	priceIn := fs.Int64("price-in", 0, "override: micro-units per million input tokens")
	priceOut := fs.Int64("price-out", 0, "override: micro-units per million output tokens")
	cost := fs.String("cost", "", "fixed cost to record for the command, in whole units")
	category := fs.String("category", "", "category for the entry (required)")
	currency := fs.String("currency", "USD", "currency code")
	memo := fs.String("memo", "", "free-text memo")
	timeout := fs.Duration("timeout", 0, "kill the command after this long (0 = no limit)")
	dryRun := fs.Bool("dry-run", false, "print what would be recorded, write nothing")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *category == "" {
		return errors.New("-category is required")
	}
	rest := fs.Args()

	// Mode 1: price an LLM call from token counts.
	if *model != "" || *priceIn != 0 || *priceOut != 0 {
		if len(rest) > 0 {
			return errors.New("meter: use either token pricing (--model) or a command, not both")
		}
		price := meter.Price{InputPerMTok: *priceIn, OutputPerMTok: *priceOut}
		if *model != "" && *priceIn == 0 && *priceOut == 0 {
			p, err := meter.DefaultPrices().Lookup(*model)
			if err != nil {
				return err
			}
			price = p
		}
		micros, err := price.Cost(meter.Usage{InputTokens: *inTok, OutputTokens: *outTok})
		if err != nil {
			return err
		}
		if micros == 0 {
			fmt.Println("meter: cost is 0, nothing recorded")
			return nil
		}
		memoText := *memo
		if memoText == "" {
			memoText = fmt.Sprintf("%s in=%d out=%d", orDefault(*model, "llm"), *inTok, *outTok)
		}
		return recordCost(micros, *category, *currency, memoText, *dryRun)
	}

	// Mode 2: run a command and meter it.
	if len(rest) == 0 {
		return errors.New("meter: give a command after --, or use --model to price an LLM call")
	}

	// Validate the fixed cost before the child runs. Parsing it afterwards
	// would mean a typo in --cost leaves a command that really did spend money
	// unmetered, which is the one failure mode a metering tool must not have.
	var fixedCost int64
	if *cost != "" {
		micros, err := parseAmount(*cost)
		if err != nil {
			return fmt.Errorf("meter: --cost: %w", err)
		}
		if micros <= 0 {
			return fmt.Errorf("meter: --cost must be positive, got %q", *cost)
		}
		fixedCost = micros
	}

	res, err := meter.Run(contextBackground(), rest, *timeout)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "meter: exit %d in %s\n", res.ExitCode, res.Duration.Round(time.Millisecond))

	if fixedCost > 0 {
		memoText := *memo
		if memoText == "" {
			memoText = fmt.Sprintf("%s exit=%d dur=%s", rest[0], res.ExitCode, res.Duration.Round(time.Millisecond))
		}
		if err := recordCost(fixedCost, *category, *currency, memoText, *dryRun); err != nil {
			return err
		}
	}
	if !res.Succeeded() {
		// Propagate the command's failure so a supervisor sees it.
		os.Exit(res.ExitCode)
	}
	return nil
}

func recordCost(micros int64, category, currency, memo string, dryRun bool) error {
	if dryRun {
		fmt.Printf("would record cost %s %s  %s  %s\n", formatMicros(micros), strings.ToUpper(currency), category, memo)
		return nil
	}
	l, err := ledger.Open(ledgerPath())
	if err != nil {
		return err
	}
	e, err := l.Append(ledger.Entry{
		Kind:     ledger.KindCost,
		Amount:   micros,
		Currency: strings.ToUpper(currency),
		Category: category,
		Memo:     memo,
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s #%d  %s %s  %s  %s\n",
		e.Kind, e.Seq, formatMicros(e.Amount), e.Currency, e.Category, e.Hash[:12])
	return nil
}

func cmdExport(args []string) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	out := fs.String("out", "", "output path (default: stdout)")
	doSign := fs.Bool("sign", true, "sign the export with the agent identity")
	if err := fs.Parse(args); err != nil {
		return err
	}

	meta, err := loadMeta()
	if err != nil {
		return err
	}
	l, err := ledger.Open(ledgerPath())
	if err != nil {
		return err
	}
	doc, err := export.Build(meta.Agent, meta.Chain, meta.Account, l)
	if err != nil {
		return err
	}
	if *doSign {
		kp, err := sign.Load(keyPath())
		if err != nil {
			return fmt.Errorf("load identity: %w", err)
		}
		if err := doc.Sign(kp); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if *out == "" {
		_, err = os.Stdout.Write(append(b, '\n'))
		return err
	}
	return os.WriteFile(*out, append(b, '\n'), 0o644)
}

func cmdVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	in := fs.String("in", "", "ledger document to verify (default: the local ledger)")
	receipt := fs.String("receipt", "", "anchor receipt to check (against --in when given, else the local ledger)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *receipt != "" && *in == "" {
		return verifyReceipt(*receipt)
	}

	if *in == "" {
		l, err := ledger.Open(ledgerPath())
		if err != nil {
			return err
		}
		if err := l.Verify(); err != nil {
			return err
		}
		fmt.Printf("local ledger OK (%d entries)\n", len(l.Entries()))
		return nil
	}

	b, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	doc, err := export.Parse(b)
	if err != nil {
		return err
	}
	problems := doc.Verify()
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintf(os.Stderr, "  ✗ %s\n", p)
		}
		return fmt.Errorf("%s failed verification (%d problems)", *in, len(problems))
	}
	fmt.Printf("%s OK — %d entries, digest %s…\n", *in, len(doc.Entries), doc.Digest[:12])
	if doc.MerkleRoot != "" {
		fmt.Printf("  merkle root %s…\n", doc.MerkleRoot[:12])
	}
	for _, t := range doc.Totals {
		fmt.Printf("  %s net %s (%d entries)\n", t.Currency, formatMicros(t.Net), t.Entries)
	}
	if *receipt != "" {
		rb, err := os.ReadFile(*receipt)
		if err != nil {
			return err
		}
		rec, err := anchor.Parse(rb)
		if err != nil {
			return err
		}
		if err := rec.VerifyPrefix(doc.Entries); err != nil {
			return fmt.Errorf("%s: %w", *receipt, err)
		}
		fmt.Printf("%s OK — root %s… covers the first %d entries\n", *receipt, rec.Root[:12], rec.Entries)
		if rec.ExplorerURL != "" {
			fmt.Printf("  anchored: %s\n", rec.ExplorerURL)
		}
	}
	return nil
}

func verifyReceipt(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	rec, err := anchor.Parse(b)
	if err != nil {
		return err
	}
	l, err := ledger.Open(ledgerPath())
	if err != nil {
		return err
	}
	if err := rec.Verify(l); err != nil {
		return err
	}
	fmt.Printf("%s OK — root %s… covers %d entries\n", path, rec.Root[:12], rec.Entries)
	if rec.ExplorerURL != "" {
		fmt.Printf("  anchored: %s\n", rec.ExplorerURL)
	}
	return nil
}

func cmdAnchor(args []string) error {
	fs := flag.NewFlagSet("anchor", flag.ExitOnError)
	out := fs.String("out", "", "write the receipt here (default: alongside the ledger)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	meta, err := loadMeta()
	if err != nil {
		return err
	}
	l, err := ledger.Open(ledgerPath())
	if err != nil {
		return err
	}

	// The local publisher is the only one that writes anything in v0.1.0. A
	// Hedera submitter drops in behind the same Publisher interface.
	pub := anchor.LocalPublisher{Dir: stateDir()}
	rec, err := anchor.New(l, pub)
	if err != nil {
		return err
	}
	// The publisher recorded the root locally, so the receipt says "local".
	// The agent's settlement chain is recorded alongside it as metadata: a
	// receipt that claimed "hedera" here would assert an on-chain anchor that
	// never happened.
	rec.SettlementChain = meta.Chain
	rec.SettlementNetwork = meta.Network

	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	path := *out
	if path == "" {
		path = filepath.Join(stateDir(), "anchor.json")
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("anchored %d entries\n", rec.Entries)
	fmt.Printf("  root:     %s\n", rec.Root)
	fmt.Printf("  receipt:  %s\n", path)
	fmt.Printf("  anchored: %s\n", rec.Chain)
	if rec.SettlementChain != "" {
		fmt.Printf("  agent on: %s\n", rec.SettlementChain)
	}
	return nil
}

func cmdProve(args []string) error {
	fs := flag.NewFlagSet("prove", flag.ExitOnError)
	seq := fs.Uint64("seq", 0, "sequence number of the entry to prove (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !isFlagSet(fs, "seq") {
		return errors.New("-seq is required")
	}

	meta, err := loadMeta()
	if err != nil {
		return err
	}
	l, err := ledger.Open(ledgerPath())
	if err != nil {
		return err
	}
	entries := l.Entries()
	if int(*seq) >= len(entries) {
		return fmt.Errorf("no entry with seq %d (ledger has %d entries)", *seq, len(entries))
	}
	doc, err := export.Build(meta.Agent, meta.Chain, meta.Account, l)
	if err != nil {
		return err
	}
	p, err := doc.Proof(int(*seq))
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(b, '\n'))
	return err
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8080", "listen address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	meta, err := loadMeta()
	if err != nil {
		return err
	}
	srv := api.New(api.Config{
		Agent:      meta.Agent,
		Chain:      meta.Chain,
		Account:    meta.Account,
		LedgerPath: ledgerPath(),
		KeyPath:    keyPath(),
	})
	fmt.Printf("serving %s on http://%s\n", meta.Agent, *addr)
	return httpListenAndServe(*addr, srv)
}

// isFlagSet reports whether name was explicitly provided on the command line.
func isFlagSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// parseAmount converts a decimal string to micro-units without float error.
func parseAmount(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty amount")
	}
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 6 {
		return 0, fmt.Errorf("amount %q has more than 6 decimal places", s)
	}
	for len(frac) < 6 {
		frac += "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount %q: %w", s, err)
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount %q: %w", s, err)
	}
	v := w*1_000_000 + f
	if neg {
		v = -v
	}
	return v, nil
}

func formatMicros(m int64) string {
	neg := m < 0
	if neg {
		m = -m
	}
	s := fmt.Sprintf("%d.%06d", m/1_000_000, m%1_000_000)
	s = strings.TrimRight(s, "0")
	s = strings.TrimSuffix(s, ".")
	if neg {
		s = "-" + s
	}
	return s
}
