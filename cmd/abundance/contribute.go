// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/project-abundance/abundance/internal/contribute"
	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/policy"
)

// cmdConsent handles `abundance consent set|show`. Consent is a local file. Only
// flags that are given change anything, so a setting is never reset by accident.
func cmdConsent(out, errOut io.Writer, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(errOut, "usage: abundance consent set|show [--data-dir DIR] [flags]\n")
		return 2
	}
	switch args[0] {
	case "show":
		return consentShow(out, errOut, args[1:])
	case "set":
		return consentSet(out, errOut, args[1:])
	default:
		fmt.Fprintf(errOut, "abundance: consent: unknown subcommand %q\n", args[0])
		return 2
	}
}

func consentShow(out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("consent show", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("data-dir", defaultDataDir(), "node data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c, err := policy.Load(*dir)
	if err != nil {
		return fail(errOut, err)
	}
	printConsent(out, c)
	return 0
}

func consentSet(out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("consent set", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("data-dir", defaultDataDir(), "node data directory")
	enable := fs.Bool("contribute", false, "allow `contribute start` to run approved work")
	disable := fs.Bool("no-contribute", false, "turn contribution off")
	dailyUSD := fs.Float64("daily-api-usd", 0, "daily paid API cap in USD (0 = no paid calls)")
	maxMinutes := fs.Int("max-minutes", 30, "time cap per `contribute start` session")
	executors := fs.String("executors", "", "comma-separated approved executor ids")
	adapters := fs.String("adapters", "", "comma-separated adapters: none,ollama,openai-compatible")
	campaigns := fs.String("approve-campaigns", "", "comma-separated campaign ids this node trusts")
	ollamaURL := fs.String("ollama-url", "", "loopback Ollama base URL, e.g. http://127.0.0.1:11434")
	ollamaModel := fs.String("ollama-model", "", "Ollama model name")
	openaiURL := fs.String("openai-url", "", "paid chat-completions base URL (https)")
	openaiModel := fs.String("openai-model", "", "paid model name")
	openaiKeyEnv := fs.String("openai-key-env", "", "NAME of the environment variable holding the API key")
	priceIn := fs.Float64("openai-price-in", 0, "USD per million input tokens")
	priceOut := fs.Float64("openai-price-out", 0, "USD per million output tokens")
	openaiKeyFile := fs.String("openai-key-file", "", "local file holding the API key (mode 0600, or a Windows ACL private to you)")
	scope := registerScopeFlags(fs)
	trust := registerTrustFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *enable && *disable {
		fmt.Fprintln(errOut, "abundance: consent: --contribute and --no-contribute conflict")
		return 2
	}

	c, err := policy.Load(*dir)
	if err != nil {
		return fail(errOut, err)
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["contribute"] {
		c.ContributionEnabled = *enable
	}
	if set["no-contribute"] {
		c.ContributionEnabled = !*disable
	}
	if set["daily-api-usd"] {
		c.DailyAPIUSD = *dailyUSD
	}
	if set["max-minutes"] {
		c.MaxMinutes = *maxMinutes
	}
	if set["executors"] {
		c.AllowedExecutors = splitList(*executors)
	}
	if set["adapters"] {
		c.AllowedAdapters = splitList(*adapters)
	}
	if set["approve-campaigns"] {
		c.ApprovedCampaigns = splitList(*campaigns)
	}
	if set["ollama-url"] || set["ollama-model"] {
		if c.Ollama == nil {
			c.Ollama = &policy.OllamaConfig{}
		}
		if set["ollama-url"] {
			c.Ollama.BaseURL = *ollamaURL
		}
		if set["ollama-model"] {
			c.Ollama.Model = *ollamaModel
		}
	}
	scope.apply(&c, set)
	if err := trust.apply(&c, set); err != nil {
		return fail(errOut, err)
	}
	if set["openai-url"] || set["openai-model"] || set["openai-key-env"] || set["openai-key-file"] || set["openai-price-in"] || set["openai-price-out"] {
		if c.OpenAI == nil {
			c.OpenAI = &policy.OpenAIConfig{}
		}
		if set["openai-key-file"] {
			c.OpenAI.APIKeyFile = *openaiKeyFile
		}
		if set["openai-url"] {
			c.OpenAI.BaseURL = *openaiURL
		}
		if set["openai-model"] {
			c.OpenAI.Model = *openaiModel
		}
		if set["openai-key-env"] {
			c.OpenAI.APIKeyEnv = *openaiKeyEnv
		}
		if set["openai-price-in"] {
			c.OpenAI.PriceInUSDPerMTok = *priceIn
		}
		if set["openai-price-out"] {
			c.OpenAI.PriceOutUSDPerMTok = *priceOut
		}
	}
	if err := policy.Save(*dir, c); err != nil {
		return fail(errOut, err)
	}
	printConsent(out, c)
	return 0
}

// cmdContribute handles `abundance contribute start|stop|verify`.
func cmdContribute(ctx context.Context, out, errOut io.Writer, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(errOut, "usage: abundance contribute start|stop|verify [--data-dir DIR] ...\n")
		return 2
	}
	switch args[0] {
	case "start":
		return contributeStart(ctx, out, errOut, args[1:])
	case "stop":
		return contributeStop(out, errOut, args[1:])
	case "verify":
		return contributeVerify(ctx, out, errOut, args[1:])
	default:
		fmt.Fprintf(errOut, "abundance: contribute: unknown subcommand %q\n", args[0])
		return 2
	}
}

// newContributeNode opens the node's store and loads its identity and consent.
func newContributeNode(ctx context.Context, dir, python, workerDir string) (*contribute.Node, func(), error) {
	p := nodePaths{dir: dir}
	if err := p.ensureDir(); err != nil {
		return nil, nil, err
	}
	c, err := policy.Load(dir)
	if err != nil {
		return nil, nil, err
	}
	_, index, err := p.openStore(ctx)
	if err != nil {
		return nil, nil, err
	}
	id, err := p2p.LoadOrCreateIdentity(filepath.Join(dir, keyFileName))
	if err != nil {
		_ = index.Close()
		return nil, nil, err
	}
	worker := contribute.DefaultWorkerConfig()
	if python != "" {
		worker.Python = python
	}
	if workerDir != "" {
		worker.Dir = workerDir
	}
	node := &contribute.Node{Index: index, Signer: id, DataDir: dir, Consent: c, Worker: worker, OperatorID: c.OperatorID}
	return node, func() { _ = index.Close() }, nil
}

func contributeStart(ctx context.Context, out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("contribute start", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("data-dir", defaultDataDir(), "node data directory")
	python := fs.String("python", "", "Python interpreter (default $ABUNDANCE_PYTHON or python)")
	workerDir := fs.String("worker-dir", "", "directory containing abundance_worker (default $ABUNDANCE_WORKER_DIR or worker)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	node, closeFn, err := newContributeNode(ctx, *dir, *python, *workerDir)
	if err != nil {
		return fail(errOut, err)
	}
	defer closeFn()
	if !node.Consent.ContributionEnabled {
		fmt.Fprintln(errOut, "abundance: contribution is off. Run `abundance consent set --contribute` first.")
		return 1
	}
	// Ctrl+C aborts the current worker run; that run is recorded as a failed result.
	ctx, cancel := signalContext(ctx)
	defer cancel()
	sum, err := node.Contribute(ctx)
	if err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "attempted %d, succeeded %d, failed %d\n", sum.Attempted, sum.Succeeded, sum.Failed)
	for _, s := range sum.Skipped {
		fmt.Fprintf(out, "skipped %s\n", s)
	}
	fmt.Fprintf(out, "stopped: %s\n", sum.Stopped)
	return 0
}

func contributeStop(out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("contribute stop", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("data-dir", defaultDataDir(), "node data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := contribute.RequestStop(*dir); err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintln(out, "stop requested; a running `contribute start` ends after its current task")
	return 0
}

func contributeVerify(ctx context.Context, out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("contribute verify", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("data-dir", defaultDataDir(), "node data directory")
	resultID := fs.String("result", "", "result.submitted event id to re-run (sha256:...)")
	python := fs.String("python", "", "Python interpreter")
	workerDir := fs.String("worker-dir", "", "worker directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *resultID == "" {
		return fail(errOut, errors.New("--result is required"))
	}
	node, closeFn, err := newContributeNode(ctx, *dir, *python, *workerDir)
	if err != nil {
		return fail(errOut, err)
	}
	defer closeFn()
	if !node.Consent.PublishEvidence {
		return fail(errOut, policy.ErrPublishEvidenceOff)
	}
	verdict, err := node.Verify(ctx, strings.TrimSpace(*resultID))
	if err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "verdict: %s\n", verdict)
	return 0
}

func printConsent(out io.Writer, c policy.Consent) {
	fmt.Fprintf(out, "operator_id:          %s\n", orNone(c.OperatorID))
	fmt.Fprintf(out, "contribution_enabled: %v\n", c.ContributionEnabled)
	fmt.Fprintf(out, "external_model:       %v\n", c.ExternalModel)
	fmt.Fprintf(out, "daily_api_usd:        %v\n", c.DailyAPIUSD)
	fmt.Fprintf(out, "publish_evidence:     %v\n", c.PublishEvidence)
	fmt.Fprintf(out, "relay:                %v (max %d kbps)\n", c.Relay, c.MaxRelayKbps)
	fmt.Fprintf(out, "archive:              %v (max %d GB)\n", c.Archive, c.MaxArchiveGB)
	fmt.Fprintf(out, "max_minutes:          %d\n", c.MaxMinutes)
	fmt.Fprintf(out, "max_input_kb:         %d\n", c.MaxInputKB)
	fmt.Fprintf(out, "max_output_kb:        %d\n", c.MaxOutputKB)
	fmt.Fprintf(out, "max_memory_mb:        %d\n", c.MaxMemoryMB)
	fmt.Fprintf(out, "max_disk_mb:          %d\n", c.MaxDiskMB)
	fmt.Fprintf(out, "allowed_executors:    %s\n", joinOrNone(c.AllowedExecutors))
	fmt.Fprintf(out, "allowed_adapters:     %s\n", joinOrNone(c.AllowedAdapters))
	fmt.Fprintf(out, "approved_campaigns:   %s\n", joinOrNone(c.ApprovedCampaigns))
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// scopeFlags are the per-role consent flags: publishing evidence, external
// models, relay and archive roles, and the resource caps every run is checked against.
type scopeFlags struct {
	operatorID      *string
	publishEvidence *bool
	externalModel   *bool
	relay           *bool
	archive         *bool
	maxRelayKbps    *int
	maxArchiveGB    *int
	maxInputKB      *int
	maxOutputKB     *int
	maxMemoryMB     *int
	maxDiskMB       *int
}

func registerScopeFlags(fs *flag.FlagSet) scopeFlags {
	return scopeFlags{
		operatorID:      fs.String("operator-id", "", "operator label for verify.report independence (letters, digits, . _ : -)"),
		publishEvidence: fs.Bool("publish-evidence", false, "allow `contribute verify` to publish a verify.report"),
		externalModel:   fs.Bool("external-model", false, "allow a paid external model (needs --daily-api-usd above 0)"),
		relay:           fs.Bool("relay", false, "consent to relay for other peers (opt-out by default)"),
		archive:         fs.Bool("archive", false, "consent to archive artifacts for other peers (opt-out by default)"),
		maxRelayKbps:    fs.Int("max-relay-kbps", 0, "relay bandwidth cap in kbps (0 = none)"),
		maxArchiveGB:    fs.Int("max-archive-gb", 0, "archive storage cap in GB (0 = none)"),
		maxInputKB:      fs.Int("max-input-kb", policy.DefaultMaxInputKB, "largest task input accepted, KiB"),
		maxOutputKB:     fs.Int("max-output-kb", policy.DefaultMaxOutputKB, "largest worker result accepted, KiB"),
		maxMemoryMB:     fs.Int("max-memory-mb", policy.DefaultMaxMemoryMB, "memory cap per run, MiB (validated; see V07-03 limitations)"),
		maxDiskMB:       fs.Int("max-disk-mb", policy.DefaultMaxDiskMB, "scratch disk cap per run, MiB"),
	}
}

// apply sets only the flags the user gave. A flag that is not given keeps its saved value.
func (f scopeFlags) apply(c *policy.Consent, set map[string]bool) {
	if set["operator-id"] {
		c.OperatorID = *f.operatorID
	}
	if set["publish-evidence"] {
		c.PublishEvidence = *f.publishEvidence
	}
	if set["external-model"] {
		c.ExternalModel = *f.externalModel
	}
	if set["relay"] {
		c.Relay = *f.relay
	}
	if set["archive"] {
		c.Archive = *f.archive
	}
	if set["max-relay-kbps"] {
		c.MaxRelayKbps = *f.maxRelayKbps
	}
	if set["max-archive-gb"] {
		c.MaxArchiveGB = *f.maxArchiveGB
	}
	if set["max-input-kb"] {
		c.MaxInputKB = *f.maxInputKB
	}
	if set["max-output-kb"] {
		c.MaxOutputKB = *f.maxOutputKB
	}
	if set["max-memory-mb"] {
		c.MaxMemoryMB = *f.maxMemoryMB
	}
	if set["max-disk-mb"] {
		c.MaxDiskMB = *f.maxDiskMB
	}
}

func splitList(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func joinOrNone(in []string) string {
	if len(in) == 0 {
		return "(none)"
	}
	return strings.Join(in, ", ")
}

// signalContext cancels ctx on Ctrl+C.
func signalContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt)
}
