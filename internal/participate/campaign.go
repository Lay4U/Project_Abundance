// SPDX-License-Identifier: Apache-2.0

// Package participate is the manual-participation path: a person takes a public
// task out of a campaign, answers it in their own tool, and brings the answer
// back. Nothing here calls a model, shares a credential, or runs remote work.
package participate

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/project-abundance/abundance/internal/contribute"
	"github.com/project-abundance/abundance/internal/eval"
)

// ResolveCampaign turns an argument into a campaign directory. The argument is
// either a directory or a campaign id, which is looked up under campaigns/.
func ResolveCampaign(arg string) (string, error) {
	if isDir(arg) {
		return arg, nil
	}
	candidate := filepath.Join("campaigns", arg)
	if isDir(candidate) {
		return candidate, nil
	}
	return "", fmt.Errorf("participate: no campaign directory %q (also tried %s)", arg, candidate)
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// LoadCampaign checks the whole campaign directory against its manifest.
func LoadCampaign(dir string) (*eval.Campaign, error) {
	return eval.LoadCampaign(dir)
}

// Inspect writes the read-only summary of a campaign. It prints digests, the
// evaluation and verification rules, the license and the canary's presence. It
// never prints task answers, the canary value, or anything under private/.
func Inspect(w io.Writer, c *eval.Campaign) {
	m := c.Manifest
	fmt.Fprintf(w, "campaign      %s\n", m.CampaignID)
	fmt.Fprintf(w, "manifest      %s (schema %s)\n", c.ManifestDigest, m.Schema)
	fmt.Fprintf(w, "synthetic     %t\n", m.Synthetic)
	fmt.Fprintf(w, "license       %s (LICENSE listed in manifest)\n", m.License)
	fmt.Fprintf(w, "canary        present in manifest and in every task record (value not printed)\n")
	fmt.Fprintf(w, "tasks         dev %d, heldout %d (inputs only; answers are not exported)\n",
		len(c.Splits["dev"].Tasks), len(c.Splits["heldout"].Tasks))
	fmt.Fprintf(w, "evaluation    %s\n", c.EvaluationDigest)
	fmt.Fprintf(w, "scorer        %s, normalization %s\n", c.Prereg.Scorer.ID, c.Prereg.Scorer.Normalization)
	arms := make([]string, 0, len(c.Prereg.Arms))
	for id := range c.Prereg.Arms {
		arms = append(arms, id)
	}
	sort.Strings(arms)
	for _, id := range arms {
		a := c.Prereg.Arms[id]
		fmt.Fprintf(w, "  arm %s: attempts %d, aggregation %s\n", id, a.Attempts, a.Aggregation)
	}
	fmt.Fprintf(w, "statistics    paired bootstrap, %d resamples, seed %d\n",
		c.Prereg.Statistics.PairedBootstrap.Resamples, c.Prereg.Statistics.PairedBootstrap.Seed)
	fmt.Fprintf(w, "verification  %s (contribute verify; re-runs adapter none results only)\n",
		contribute.VerifierPolicy)
	fmt.Fprintf(w, "commitment    %s (held-out answers; answers are revealed only after scoring)\n", c.Commitment)
}
