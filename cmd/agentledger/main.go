// Command agentledger gives an autonomous agent its own books.
//
//	agentledger init      --agent my-agent --chain hedera:testnet:0.0.1234
//	agentledger cost      --amount 0.0042 --category llm.tokens --memo "gpt call"
//	agentledger revenue   --amount 12.50 --category payment.in --ref 0.0.1234@1700000000.000000000
//	agentledger totals
//	agentledger export    --out pnl.json --sign
//	agentledger verify    --in pnl.json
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

	"github.com/shaoyanji/agentledger/internal/chain"
	"github.com/shaoyanji/agentledger/internal/export"
	"github.com/shaoyanji/agentledger/internal/ledger"
	"github.com/shaoyanji/agentledger/internal/sign"
)

const usage = `agentledger — verifiable books for autonomous agents

Usage:
  agentledger <command> [flags]

Commands:
  init      Create a ledger and an agent identity
  cost      Record money the agent spent
  revenue   Record money the agent earned
  totals    Print the running P&L
  export    Write a signed, portable ledger document
  verify    Verify a ledger document or the local ledger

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
	case "export":
		err = cmdExport(args)
	case "verify":
		err = cmdVerify(args)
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
	if err := fs.Parse(args); err != nil {
		return err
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
	for _, t := range doc.Totals {
		fmt.Printf("  %s net %s (%d entries)\n", t.Currency, formatMicros(t.Net), t.Entries)
	}
	return nil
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
