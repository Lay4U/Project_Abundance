// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/project-abundance/abundance/internal/eval"
)

// cmdEval implements `abundance eval run --campaign DIR --submissions DIR --out DIR`
// with optional --split dev|heldout and --heldout-answers FILE. It scores the
// submitted answers only; it never calls a model or runs a tool.
func cmdEval(out, errOut io.Writer, args []string) int {
	const usageLine = "abundance eval: usage: abundance eval run --campaign DIR --submissions DIR --out DIR [--split dev|heldout] [--heldout-answers FILE]"
	if len(args) == 0 || args[0] != "run" {
		fmt.Fprintln(errOut, usageLine)
		return 2
	}
	fs := flag.NewFlagSet("eval run", flag.ContinueOnError)
	fs.SetOutput(errOut)
	campaign := fs.String("campaign", "", "campaign directory (manifest.json, preregistration.json, tasks)")
	submissions := fs.String("submissions", "", "submission set directory (origin.json, <arm>/results.jsonl, artifacts/)")
	outDir := fs.String("out", "", "output directory for report.json, report.md, bundle.json")
	split := fs.String("split", "dev", "split to score: dev or heldout")
	answers := fs.String("heldout-answers", "", "revealed held-out answers; must match heldout_answers.sha256")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *campaign == "" || *submissions == "" || *outDir == "" {
		fmt.Fprintln(errOut, usageLine)
		return 2
	}
	res, err := eval.Run(eval.Options{
		CampaignDir:    *campaign,
		SubmissionsDir: *submissions,
		OutDir:         *outDir,
		Split:          *split,
		HeldoutAnswers: *answers,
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
