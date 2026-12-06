// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/project-abundance/abundance/internal/eval"
	"github.com/project-abundance/abundance/internal/participate"
)

const evalUsageLine = "abundance eval: usage: abundance eval run --campaign DIR --submissions DIR --out DIR [--split dev|heldout] [--heldout-answers FILE] [--import-bundle FILE ...] | abundance eval generate ..."

// stringList is a repeatable flag.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

// cmdEval implements `abundance eval run` and `abundance eval generate`.
// Scoring never calls a model; generation calls only the worker's fixed adapters.
func cmdEval(out, errOut io.Writer, args []string) int {
	if len(args) > 0 && args[0] == "generate" {
		return cmdEvalGenerate(out, errOut, args[1:])
	}
	if len(args) == 0 || args[0] != "run" {
		fmt.Fprintln(errOut, evalUsageLine)
		return 2
	}
	fs := flag.NewFlagSet("eval run", flag.ContinueOnError)
	fs.SetOutput(errOut)
	campaign := fs.String("campaign", "", "campaign directory (manifest.json, preregistration.json, tasks)")
	submissions := fs.String("submissions", "", "submission set directory (origin.json, <arm>/results.jsonl, artifacts/)")
	outDir := fs.String("out", "", "output directory for report.json, report.md, bundle.json")
	split := fs.String("split", "dev", "split to score: dev or heldout")
	answers := fs.String("heldout-answers", "", "revealed held-out answers; must match heldout_answers.sha256")
	var imports stringList
	fs.Var(&imports, "import-bundle", "imported manual result bundle (repeatable); scored as the manual arm")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *campaign == "" || *submissions == "" || *outDir == "" {
		fmt.Fprintln(errOut, evalUsageLine)
		return 2
	}
	imported, err := loadImportedBundles(*campaign, imports)
	if err != nil {
		return fail(errOut, err)
	}
	res, err := eval.Run(eval.Options{
		CampaignDir:    *campaign,
		SubmissionsDir: *submissions,
		OutDir:         *outDir,
		Split:          *split,
		HeldoutAnswers: *answers,
		Imported:       imported,
	})
	if err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "label: %s\nreport: %s\nbundle: %s\n", res.Label, res.ReportSHA256, res.Bundle)
	if strings.Contains(res.Label, "fixture") {
		fmt.Fprintln(out, "NOTE: fixture-only. No real model outputs were scored.")
	}
	return 0
}

// loadImportedBundles runs the same checks as `result import` on each bundle and
// returns the answers for scoring. Nothing is stored in the index.
func loadImportedBundles(campaignDir string, files []string) ([]eval.Imported, error) {
	if len(files) == 0 {
		return nil, nil
	}
	c, err := participate.LoadCampaign(campaignDir)
	if err != nil {
		return nil, err
	}
	var out []eval.Imported
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		checked, err := participate.CheckResult(c, raw)
		if err != nil {
			return nil, fmt.Errorf("import bundle %s: %w", f, err)
		}
		out = append(out, eval.Imported{Record: checked.Bundle.Record, Answer: checked.Bundle.Answer})
	}
	return out, nil
}
