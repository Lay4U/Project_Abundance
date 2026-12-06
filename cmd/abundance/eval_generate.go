// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/project-abundance/abundance/internal/contribute"
	"github.com/project-abundance/abundance/internal/eval"
	"github.com/project-abundance/abundance/internal/policy"
)

const evalGenerateUsage = "usage: abundance eval generate --campaign DIR --adapter none|ollama|openai-compatible --budget-tokens N --out DIR [--split dev] [--arms S1,S2,S3,S4] [--data-dir DIR] [--ollama-url URL --model NAME] [--openai-url URL --openai-model NAME --api-key-env VAR --price-in-micros-per-mtok N --price-out-micros-per-mtok N --max-api-cost-micros N] [--timeout-s N] [--max-output-tokens N]\n"

// cmdEvalGenerate handles `abundance eval generate`. It writes one submission set
// (origin.json, <arm>/results.jsonl, artifacts/, generation.json) for `eval run`.
// The adapter is one of the worker's fixed adapters; no tools are run.
func cmdEvalGenerate(out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("eval generate", flag.ContinueOnError)
	fs.SetOutput(errOut)
	campaign := fs.String("campaign", "", "campaign directory")
	split := fs.String("split", "dev", "split to generate for; only dev is allowed in this release")
	adapter := fs.String("adapter", "", "none, ollama or openai-compatible")
	arms := fs.String("arms", "S1,S2,S3,S4", "comma-separated arms to generate")
	budget := fs.Int64("budget-tokens", 0, "token budget for the whole run, estimated before each call")
	outDir := fs.String("out", "", "empty output directory for the submission set")
	dataDir := fs.String("data-dir", defaultDataDir(), "node data directory (holds consent)")
	ollamaURL := fs.String("ollama-url", "http://127.0.0.1:11434", "Ollama base URL (loopback only)")
	model := fs.String("model", "", "Ollama model name")
	openaiURL := fs.String("openai-url", "", "paid API base URL (https)")
	openaiModel := fs.String("openai-model", "", "paid API model name")
	apiKeyEnv := fs.String("api-key-env", "", "environment variable that holds the paid API key (the value is never printed)")
	priceIn := fs.Int64("price-in-micros-per-mtok", 0, "paid input price, micro-USD per million tokens")
	priceOut := fs.Int64("price-out-micros-per-mtok", 0, "paid output price, micro-USD per million tokens")
	maxCost := fs.Int64("max-api-cost-micros", 0, "paid cap for this run, micro-USD")
	timeoutS := fs.Int64("timeout-s", 30, "per-call timeout in seconds")
	maxOut := fs.Int64("max-output-tokens", 32, "output cap per call")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *campaign == "" || *adapter == "" || *outDir == "" || *budget <= 0 {
		fmt.Fprint(errOut, evalGenerateUsage)
		return 2
	}
	if *split != "dev" {
		fmt.Fprintln(errOut, "eval generate: only the dev split can be generated in this release")
		return 2
	}
	consent, err := policy.Load(*dataDir)
	if err != nil {
		return fail(errOut, err)
	}
	cost, err := eval.GenerateCost(consent, *adapter, *maxCost)
	if err != nil {
		return fail(errOut, err)
	}
	config, err := generatorConfig(*adapter, generatorFlags{
		timeoutS: *timeoutS, maxOut: *maxOut, cost: cost,
		ollamaURL: *ollamaURL, model: *model,
		openaiURL: *openaiURL, openaiModel: *openaiModel, apiKeyEnv: *apiKeyEnv,
		priceIn: *priceIn, priceOut: *priceOut,
	})
	if err != nil {
		return fail(errOut, err)
	}
	worker := contribute.DefaultWorkerConfig()
	res, err := eval.Generate(context.Background(), eval.GenerateOptions{
		CampaignDir:       *campaign,
		Split:             *split,
		Adapter:           *adapter,
		Arms:              splitArms(*arms),
		BudgetTokens:      *budget,
		OutDir:            *outDir,
		Python:            worker.Python,
		WorkerDir:         worker.Dir,
		Config:            config,
		MaxRuntimeSeconds: *timeoutS,
		MaxAPICostMicros:  cost,
	})
	if err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "generated %d attempts for split %s into %s\n", res.Attempts, *split, res.OutDir)
	fmt.Fprintf(out, "origin: %s\n", res.Origin)
	fmt.Fprintf(out, "calls: %d, refused by budget: %d, estimated tokens spent: %d of %d\n", res.Calls, res.Refused, res.SpentTokens, *budget)
	if *adapter == eval.AdapterNone {
		fmt.Fprintln(out, "NOTE: adapter none is a deterministic fixture. No real model was called.")
	}
	return 0
}

type generatorFlags struct {
	timeoutS, maxOut, cost int64
	ollamaURL, model       string
	openaiURL, openaiModel string
	apiKeyEnv              string
	priceIn, priceOut      int64
}

// generatorConfig builds the worker config object for the chosen adapter. The
// worker enforces its own rules on top of the consent check done by the caller.
func generatorConfig(adapter string, f generatorFlags) (map[string]any, error) {
	cfg := map[string]any{
		"adapter":       adapter,
		"timeout_s":     float64(f.timeoutS),
		"budget_micros": f.cost,
	}
	switch adapter {
	case eval.AdapterNone:
	case eval.AdapterOllama:
		if f.model == "" {
			return nil, fmt.Errorf("eval generate: ollama needs --model")
		}
		cfg["ollama"] = map[string]any{"base_url": f.ollamaURL, "model": f.model, "max_output_tokens": f.maxOut}
	case eval.AdapterOpenAICompatible:
		if f.openaiModel == "" || f.apiKeyEnv == "" || f.openaiURL == "" {
			return nil, fmt.Errorf("eval generate: openai-compatible needs --openai-url, --openai-model and --api-key-env")
		}
		cfg["allow_paid"] = true
		cfg["openai"] = map[string]any{
			"base_url": f.openaiURL, "model": f.openaiModel, "api_key_env": f.apiKeyEnv,
			"price_in_micros_per_mtok": f.priceIn, "price_out_micros_per_mtok": f.priceOut,
			"max_output_tokens": f.maxOut,
		}
	default:
		return nil, fmt.Errorf("eval generate: unknown adapter %q", adapter)
	}
	return cfg, nil
}

func splitArms(s string) []string {
	var out []string
	for _, a := range strings.Split(s, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}
