// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/project-abundance/abundance/internal/policy"
)

// trustFlags are the authority flags of `consent set`: which key created an
// approved campaign, and which verifier keys this node trusts (R2-H #3, #4).
type trustFlags struct {
	creators *string
	trust    *string
	untrust  *string
}

func registerTrustFlags(fs *flag.FlagSet) trustFlags {
	return trustFlags{
		creators: fs.String("approve-creator", "", "comma-separated `campaign_id=creator_key` pairs: bind an approved campaign to the key that created it"),
		trust:    fs.String("trust-verifier", "", "comma-separated `key[=operator]` verifier keys whose verify.report may count; the operator label is yours, not the report's"),
		untrust:  fs.String("untrust-verifier", "", "comma-separated verifier keys to remove from the trust list"),
	}
}

// apply sets only the flags the user gave.
func (f trustFlags) apply(c *policy.Consent, set map[string]bool) error {
	if set["approve-creator"] {
		for _, pair := range splitList(*f.creators) {
			id, key, ok := strings.Cut(pair, "=")
			if !ok || id == "" || key == "" {
				return fmt.Errorf("--approve-creator wants campaign_id=creator_key, got %q", pair)
			}
			*c = c.WithCreator(id, key)
			if !c.ApprovesCampaign(id) || !containsString(c.ApprovedCampaigns, id) {
				c.ApprovedCampaigns = append(append([]string{}, c.ApprovedCampaigns...), id)
			}
		}
	}
	if set["untrust-verifier"] {
		drop := map[string]bool{}
		for _, k := range splitList(*f.untrust) {
			drop[k] = true
		}
		kept := []policy.TrustedVerifier{}
		for _, v := range c.TrustedVerifiers {
			if !drop[v.Key] {
				kept = append(kept, v)
			}
		}
		c.TrustedVerifiers = kept
	}
	if set["trust-verifier"] {
		for _, item := range splitList(*f.trust) {
			key, operator, _ := strings.Cut(item, "=")
			next := make([]policy.TrustedVerifier, 0, len(c.TrustedVerifiers)+1)
			for _, v := range c.TrustedVerifiers {
				if v.Key != key {
					next = append(next, v)
				}
			}
			c.TrustedVerifiers = append(next, policy.TrustedVerifier{Key: key, Operator: operator})
		}
	}
	return nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func printTrust(out io.Writer, c policy.Consent) {
	if len(c.CampaignApprovals) == 0 {
		fmt.Fprintf(out, "campaign_creators:    (none bound; id-only approvals bind on first use)\n")
	}
	for _, a := range c.CampaignApprovals {
		fmt.Fprintf(out, "campaign_creator:     %s = %s\n", a.CampaignID, a.CreatorKey)
	}
	if len(c.TrustedVerifiers) == 0 {
		fmt.Fprintf(out, "trusted_verifiers:    (none; no result can be reproduced)\n")
	}
	for _, v := range c.TrustedVerifiers {
		fmt.Fprintf(out, "trusted_verifier:     %s operator=%s\n", v.Key, orNone(v.Operator))
	}
}
