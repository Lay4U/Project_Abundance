// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/project-abundance/abundance/internal/participate"
)

// cmdCampaignPublish handles `abundance campaign publish --dir DIR [--data-dir DIR] [--yes]`.
// It prints the checked plan first. Nothing is signed until the operator types y
// or passes --yes.
func cmdCampaignPublish(in io.Reader, out, errOut io.Writer, args []string) int {
	const usageLine = "usage: abundance campaign publish --dir DIR [--data-dir DIR] [--yes]\n"
	fs := flag.NewFlagSet("campaign publish", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("dir", "", "public campaign directory (no private/ content, no held-out answers)")
	dataDir := fs.String("data-dir", defaultDataDir(), "node data directory (holds the signing key and index)")
	yes := fs.Bool("yes", false, "confirm without prompting")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dir == "" {
		fmt.Fprint(errOut, usageLine)
		return 2
	}
	plan, err := participate.PlanPublish(*dir)
	if err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "campaign      %s\n", plan.CampaignID)
	fmt.Fprintf(out, "manifest      %s\n", plan.ManifestDigest)
	fmt.Fprintf(out, "evaluation    %s\n", plan.EvaluationDigest)
	fmt.Fprintf(out, "license       %s\n", plan.License)
	fmt.Fprintf(out, "dev tasks     %d (held-out tasks and answers are not published)\n", plan.DevTasks)
	fmt.Fprintf(out, "dataset       %s\n", plan.DatasetDigest)
	fmt.Fprintln(out, "will sign    campaign.create and task.create (adapter none, cost 0) into the local index")

	if !*yes && !confirmPrompt(in, out, "publish this campaign? type y to confirm: ") {
		fmt.Fprintln(errOut, "abundance: campaign not published: confirmation required (re-run with --yes to confirm)")
		return 1
	}
	ctx := context.Background()
	node, closeNode, err := newContributeNode(ctx, *dataDir, "", "")
	if err != nil {
		return fail(errOut, fmt.Errorf("%w (run `abundance init --data-dir %s` first)", err, *dataDir))
	}
	defer closeNode()
	campaignID, taskID, err := participate.Publish(ctx, node, plan)
	if err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "published campaign %s\n", campaignID)
	fmt.Fprintf(out, "published task     %s\n", taskID)
	return 0
}
