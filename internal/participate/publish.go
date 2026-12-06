// SPDX-License-Identifier: Apache-2.0

package participate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/project-abundance/abundance/internal/contribute"
	"github.com/project-abundance/abundance/internal/eval"
)

// PublishTaskName names the single task a campaign publish creates. Only the dev split is published.
const PublishTaskName = "dev"

// PublishPlan is everything `campaign publish` would sign, checked and ready to show.
// Nothing is signed while the plan is only built.
type PublishPlan struct {
	CampaignID       string
	ManifestDigest   string
	EvaluationDigest string
	License          string
	DevTasks         int
	Manifest         []byte
	Dataset          []byte
	DatasetDigest    string
}

// PlanPublish checks a campaign directory for publication. It refuses a campaign
// whose manifest, licence, canary or files do not meet the public-release rules,
// and refuses any directory that holds held-out answers or private/ content. Only
// the dev split is published, as public records: id, question and answer.
func PlanPublish(dir string) (PublishPlan, error) {
	c, err := eval.LoadCampaign(dir)
	if err != nil {
		return PublishPlan{}, err
	}
	m := c.Manifest
	if m.Schema != eval.ManifestSchema {
		return PublishPlan{}, reject("manifest schema %q, expected %s", m.Schema, eval.ManifestSchema)
	}
	if strings.TrimSpace(m.License) == "" {
		return PublishPlan{}, reject("manifest license is missing")
	}
	if strings.TrimSpace(m.Canary) == "" {
		return PublishPlan{}, reject("manifest canary is missing")
	}
	if err := checkPublicOnly(dir, m); err != nil {
		return PublishPlan{}, err
	}
	dataset, err := devDataset(c)
	if err != nil {
		return PublishPlan{}, err
	}
	manifestRaw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return PublishPlan{}, fmt.Errorf("participate: reading manifest: %w", err)
	}
	return PublishPlan{
		CampaignID:       m.CampaignID,
		ManifestDigest:   c.ManifestDigest,
		EvaluationDigest: c.EvaluationDigest,
		License:          m.License,
		DevTasks:         len(c.Splits["dev"].Tasks),
		Manifest:         manifestRaw,
		Dataset:          dataset,
		DatasetDigest:    sha256Digest(dataset),
	}, nil
}

// checkPublicOnly rejects any private/ content and any held-out answer file,
// both in the directory tree and in the manifest's file list.
func checkPublicOnly(dir string, m eval.Manifest) error {
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || d.IsDir() {
			return err
		}
		return refuseRelPath(filepath.ToSlash(rel))
	})
	if err != nil {
		return fmt.Errorf("participate: scanning campaign: %w", err)
	}
	for rel := range m.Files {
		if err := refuseRelPath(rel); err != nil {
			return err
		}
	}
	return nil
}

// refuseRelPath applies the publication rules to one campaign-relative path.
func refuseRelPath(rel string) error {
	base := filepath.Base(rel)
	switch {
	case rel == "private" || strings.HasPrefix(rel, "private/"):
		return reject("private/ content must not be published: %s", rel)
	case strings.HasPrefix(rel, "heldout/") && strings.Contains(strings.ToLower(base), "answer"):
		return reject("held-out answers must not be published: %s", rel)
	case rel != eval.CommitmentFile && strings.Contains(strings.ToLower(base), "heldout_answers"):
		return reject("held-out answers must not be published: %s", rel)
	}
	return nil
}

// devDataset writes the dev split as exact-match records. Held-out tasks and their
// answers are never read here.
func devDataset(c *eval.Campaign) ([]byte, error) {
	sp := c.Splits["dev"]
	var buf bytes.Buffer
	for _, t := range sp.Tasks {
		answer, ok := c.DevAnswers[t.TaskID]
		if !ok || answer == "" {
			return nil, reject("dev task %s has no public answer", t.TaskID)
		}
		prompt, ok := t.Input["prompt"].(string)
		if !ok || prompt == "" {
			return nil, reject("dev task %s has no input prompt", t.TaskID)
		}
		line, err := json.Marshal(map[string]string{"id": t.TaskID, "question": prompt, "answer": answer})
		if err != nil {
			return nil, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// Publish stores the manifest and dev dataset and writes campaign.create and
// task.create through the contribute path. It returns the campaign and task ids.
func Publish(ctx context.Context, n *contribute.Node, plan PublishPlan) (string, string, error) {
	return contribute.PublishCampaign(ctx, n, contribute.CampaignSpec{
		Title:            fmt.Sprintf("%s (%s split)", plan.CampaignID, PublishTaskName),
		Manifest:         plan.Manifest,
		Dataset:          plan.Dataset,
		Adapter:          "none",
		TaskName:         PublishTaskName,
		MaxRuntimeSecs:   60,
		MaxAPICostMicros: 0,
	})
}
