// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/participate"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// cmdCampaign handles `abundance campaign inspect <campaign-dir|id>` (read-only)
// and `abundance campaign publish --dir DIR` (see publish.go).
func cmdCampaign(in io.Reader, out, errOut io.Writer, args []string) int {
	if len(args) > 0 && args[0] == "publish" {
		return cmdCampaignPublish(in, out, errOut, args[1:])
	}
	if len(args) != 2 || args[0] != "inspect" {
		fmt.Fprint(errOut, "usage: abundance campaign inspect <campaign-dir|id> | abundance campaign publish --dir DIR [--yes]\n")
		return 2
	}
	dir, err := participate.ResolveCampaign(args[1])
	if err != nil {
		return fail(errOut, err)
	}
	c, err := participate.LoadCampaign(dir)
	if err != nil {
		return fail(errOut, err)
	}
	participate.Inspect(out, c)
	return 0
}

// cmdTask handles `abundance task export <task-id> --campaign DIR --out FILE`.
func cmdTask(out, errOut io.Writer, args []string) int {
	const usageLine = "usage: abundance task export <task-id> --campaign DIR --out FILE\n"
	if len(args) < 2 || args[0] != "export" {
		fmt.Fprint(errOut, usageLine)
		return 2
	}
	taskID := args[1]
	fs := flag.NewFlagSet("task export", flag.ContinueOnError)
	fs.SetOutput(errOut)
	campaign := fs.String("campaign", "", "campaign directory or id")
	dest := fs.String("out", "", "file to write; an existing file is never overwritten")
	if err := fs.Parse(args[2:]); err != nil {
		return 2
	}
	if *campaign == "" || *dest == "" {
		fmt.Fprint(errOut, usageLine)
		return 2
	}
	dir, err := participate.ResolveCampaign(*campaign)
	if err != nil {
		return fail(errOut, err)
	}
	c, err := participate.LoadCampaign(dir)
	if err != nil {
		return fail(errOut, err)
	}
	raw, doc, err := participate.ExportTask(c, taskID)
	if err != nil {
		return fail(errOut, err)
	}
	if err := participate.WriteNew(*dest, raw); err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "exported %s (%s split) to %s\n", doc.TaskID, doc.SplitID, *dest)
	fmt.Fprintf(out, "  export digest  %s\n", digestOf(raw))
	fmt.Fprintf(out, "  input digest   %s\n", doc.InputDigest)
	fmt.Fprintf(out, "  manifest       %s\n", doc.ManifestDigest)
	fmt.Fprintf(out, "  license        %s\n", doc.License)
	return 0
}

// cmdResult handles `abundance result import --bundle FILE [--campaign DIR] [--yes]`.
func cmdResult(in io.Reader, out, errOut io.Writer, args []string) int {
	if len(args) == 0 || args[0] != "import" {
		fmt.Fprint(errOut, "usage: abundance result import --bundle FILE [--campaign DIR] [--data-dir DIR] [--yes]\n")
		return 2
	}
	fs := flag.NewFlagSet("result import", flag.ContinueOnError)
	fs.SetOutput(errOut)
	bundle := fs.String("bundle", "", "result bundle (abundance-eval-result/1 with answer and provider)")
	campaign := fs.String("campaign", "", "campaign directory or id; default campaigns/<campaign_id>")
	dir := fs.String("data-dir", defaultDataDir(), "node data directory (holds the signing key)")
	yes := fs.Bool("yes", false, "confirm without prompting")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *bundle == "" {
		fmt.Fprintln(errOut, "abundance: result import: --bundle is required")
		return 2
	}
	raw, err := os.ReadFile(*bundle)
	if err != nil {
		return fail(errOut, err)
	}
	campaignArg := *campaign
	if campaignArg == "" {
		var head struct {
			CampaignID string `json:"campaign_id"`
		}
		if err := json.Unmarshal(raw, &head); err != nil || head.CampaignID == "" {
			return fail(errOut, fmt.Errorf("bundle has no campaign_id; pass --campaign"))
		}
		campaignArg = head.CampaignID
	}
	campDir, err := participate.ResolveCampaign(campaignArg)
	if err != nil {
		return fail(errOut, err)
	}
	c, err := participate.LoadCampaign(campDir)
	if err != nil {
		return fail(errOut, err)
	}
	checked, err := participate.CheckResult(c, raw)
	if err != nil {
		return fail(errOut, err)
	}
	printImportSummary(out, checked)

	// Nothing is stored until the operator confirms. Without --yes the answer
	// must be y on stdin; a closed or empty stdin counts as no.
	if !*yes && !confirmed(in, out) {
		fmt.Fprintln(errOut, "abundance: result not imported: confirmation required (re-run with --yes to confirm)")
		return 1
	}
	return storeImport(context.Background(), out, errOut, *dir, checked)
}

func storeImport(ctx context.Context, out, errOut io.Writer, dir string, checked participate.Checked) int {
	identity, err := p2p.LoadIdentity(filepath.Join(dir, keyFileName))
	if err != nil {
		return fail(errOut, fmt.Errorf("%w (run `abundance init --data-dir %s` first)", err, dir))
	}
	_, index, err := nodePaths{dir: dir}.openStore(ctx)
	if err != nil {
		return fail(errOut, err)
	}
	defer func() { _ = index.Close() }()
	ev, err := participate.Record(ctx, index, identity, checked)
	if err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "imported result event %s\n", ev.EventID)
	fmt.Fprintf(out, "check with: abundance verify %s\n", ev.EventID)
	return 0
}

func printImportSummary(out io.Writer, ch participate.Checked) {
	b := ch.Bundle
	fmt.Fprintln(out, "checks passed: schema, campaign, license, manifest and evaluation digests, task and input digest,")
	fmt.Fprintln(out, "  answer digest, public-safety scrub, canary")
	fmt.Fprintf(out, "campaign    %s\n", b.CampaignID)
	fmt.Fprintf(out, "task        %s (%s split)\n", b.TaskID, b.SplitID)
	fmt.Fprintf(out, "arm         %s, attempt %d\n", b.Arm, b.Attempt)
	fmt.Fprintf(out, "model       %s via %s\n", b.ModelID, b.Provider)
	fmt.Fprintf(out, "answer      %d bytes, %s\n", len(b.Answer), *b.AnswerArtifactDigest)
	fmt.Fprintf(out, "license     %s\n", b.License)
	fmt.Fprintf(out, "bundle      %s\n", digestOf(ch.Raw))
}

// confirmed asks for an explicit y. Anything else, including end of input, is a no.
func confirmed(in io.Reader, out io.Writer) bool {
	return confirmPrompt(in, out, "create a signed result event for this answer? type y to confirm: ")
}

// confirmPrompt asks one question and accepts only y or yes. End of input is a no.
func confirmPrompt(in io.Reader, out io.Writer, question string) bool {
	fmt.Fprint(out, question)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// cmdVerify is an alias of `contribute verify`. It prints the verification scope
// of the result first, then runs the same code path.
func cmdVerify(ctx context.Context, out, errOut io.Writer, args []string) int {
	const usageLine = "usage: abundance verify <result-id> [--data-dir DIR] [--python P] [--worker-dir D]\n"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprint(errOut, usageLine)
		return 2
	}
	resultID := args[0]
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("data-dir", defaultDataDir(), "node data directory")
	python := fs.String("python", "", "Python interpreter")
	workerDir := fs.String("worker-dir", "", "worker directory")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if err := printVerificationScope(ctx, out, *dir, resultID); err != nil {
		return fail(errOut, err)
	}
	delegated := []string{"--data-dir", *dir, "--result", resultID}
	if *python != "" {
		delegated = append(delegated, "--python", *python)
	}
	if *workerDir != "" {
		delegated = append(delegated, "--worker-dir", *workerDir)
	}
	return contributeVerify(ctx, out, errOut, delegated)
}

// printVerificationScope reports what a result can and cannot be verified by.
func printVerificationScope(ctx context.Context, out io.Writer, dir, resultID string) error {
	_, index, err := nodePaths{dir: dir}.openStore(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = index.Close() }()
	ev, err := index.Event(ctx, resultID)
	if err != nil {
		return fmt.Errorf("reading result %s: %w", resultID, err)
	}
	adapter, _ := ev.Payload["adapter"].(string)
	fmt.Fprintf(out, "result    %s (%s, adapter %q)\n", ev.EventID, ev.Kind, adapter)
	if adapter == "manual" {
		fmt.Fprintln(out, "scope     manual answer: not re-runnable on this node; a re-run needs a deterministic adapter")
	} else {
		fmt.Fprintln(out, "scope     deterministic re-run only: adapter \"none\" is re-runnable, other adapters are not")
	}
	reports, verdicts, err := verificationReports(ctx, index, ev)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "reports   %d verify.report(s) on this result%s\n", reports, verdicts)
	return nil
}

func verificationReports(ctx context.Context, index *store.Index, ev *protocol.Event) (int, string, error) {
	events, err := index.EventsByCampaign(ctx, ev.CampaignID)
	if err != nil {
		return 0, "", fmt.Errorf("reading verify reports: %w", err)
	}
	counts := map[string]int{}
	total := 0
	for _, e := range events {
		if e.Kind != protocol.KindVerifyReport || !hasParent(e, ev.EventID) {
			continue
		}
		total++
		v, _ := e.Payload["verdict"].(string)
		counts[v]++
	}
	if total == 0 {
		return 0, "", nil
	}
	return total, fmt.Sprintf(" (reproduced %d, disputed %d)", counts["reproduced"], counts["disputed"]), nil
}

func hasParent(e *protocol.Event, id string) bool {
	for _, p := range e.Parents {
		if p == id {
			return true
		}
	}
	return false
}

// digestOf is the "sha256:<hex>" form the campaign files and events use.
func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}
