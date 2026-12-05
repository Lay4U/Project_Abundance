// SPDX-License-Identifier: Apache-2.0

package participate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/project-abundance/abundance/internal/eval"
)

// ExportSchema identifies a single exported task.
const ExportSchema = "abundance-task-export/1"

// TaskExport is the only shape a task leaves the campaign in. It carries the
// public input and the digests that tie it to the campaign. It has no field for
// the canary, an answer, or anything from private/, so a leak needs a code change.
type TaskExport struct {
	Schema           string         `json:"schema"`
	CampaignID       string         `json:"campaign_id"`
	ManifestDigest   string         `json:"manifest_digest"`
	EvaluationDigest string         `json:"evaluation_digest"`
	License          string         `json:"license"`
	TaskID           string         `json:"task_id"`
	SplitID          string         `json:"split_id"`
	Family           string         `json:"family"`
	InputDigest      string         `json:"input_digest"`
	Input            map[string]any `json:"input"`
}

// ErrNoSuchTask means the task id is in neither split of the campaign.
var ErrNoSuchTask = errors.New("participate: no such task in this campaign")

// ExportTask returns the export bytes for one task. The campaign is verified
// first, so a modified input file is refused rather than exported.
func ExportTask(c *eval.Campaign, taskID string) ([]byte, TaskExport, error) {
	var task *eval.Task
	for _, split := range []string{"dev", "heldout"} {
		if t, ok := c.Splits[split].ByID[taskID]; ok {
			task = &t
			break
		}
	}
	if task == nil {
		return nil, TaskExport{}, fmt.Errorf("%w: %s", ErrNoSuchTask, taskID)
	}
	doc := TaskExport{
		Schema:           ExportSchema,
		CampaignID:       c.Manifest.CampaignID,
		ManifestDigest:   c.ManifestDigest,
		EvaluationDigest: c.EvaluationDigest,
		License:          c.Manifest.License,
		TaskID:           task.TaskID,
		SplitID:          task.Split,
		Family:           task.Family,
		InputDigest:      task.InputDigest,
		Input:            task.Input,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, TaskExport{}, fmt.Errorf("participate: encoding export: %w", err)
	}
	return append(raw, '\n'), doc, nil
}

// WriteNew writes data to path and refuses to overwrite an existing file.
func WriteNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("participate: writing %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("participate: writing %s: %w", path, err)
	}
	return f.Close()
}
