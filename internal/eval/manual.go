// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Imported is one checked participant answer. The caller (the CLI) runs the
// import checks; this package re-validates every field again when it scores.
type Imported struct {
	Record Record
	Answer string
}

// addImported puts imported answers into the manual arm of the set and writes
// their files (manual/results.jsonl and content-addressed artifacts), so that
// the bundle written by Run can be rescored and gives the same report.
func addImported(set *SubmissionSet, imps []Imported) error {
	if len(imps) == 0 {
		return nil
	}
	if _, exists := set.Files[ManualArm+"/results.jsonl"]; exists {
		return wrap(ErrSchema, "submission set already has a %s arm", ManualArm)
	}
	sorted := append([]Imported{}, imps...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Record.TaskID != sorted[j].Record.TaskID {
			return sorted[i].Record.TaskID < sorted[j].Record.TaskID
		}
		return sorted[i].Record.Attempt < sorted[j].Record.Attempt
	})
	var lines []byte
	for _, imp := range sorted {
		rec := imp.Record
		digest := sha256Digest([]byte(imp.Answer))
		rec.AnswerArtifactDigest = &digest
		rec.Arm = ManualArm
		rec.Outcome = StatusSubmitted
		rec.VerificationState = "submitted"
		body, err := json.Marshal(rec)
		if err != nil {
			return fmt.Errorf("eval: encoding imported record: %w", err)
		}
		lines = append(lines, body...)
		lines = append(lines, '\n')
		set.Artifacts[digest] = []byte(imp.Answer)
		set.Files["artifacts/"+strings.TrimPrefix(digest, "sha256:")] = []byte(imp.Answer)
	}
	records, err := decodeRecords(ManualArm, lines)
	if err != nil {
		return err
	}
	set.Records[ManualArm] = records
	set.Files[ManualArm+"/results.jsonl"] = lines
	return nil
}
