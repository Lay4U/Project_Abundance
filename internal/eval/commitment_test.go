// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func guessable() map[string]string {
	return map[string]string{"h01": "12", "h02": "yes", "h03": "true"}
}

func TestSaltedCommitmentRevealVerifies(t *testing.T) {
	reveal, commit, err := CommitHeldout(guessable())
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyCommitment(commit, reveal); err != nil {
		t.Fatalf("honest reveal: %v", err)
	}
	cm, err := parseCommitment(commit)
	if err != nil || cm.scheme != CommitmentSalted {
		t.Fatalf("scheme %q err %v", cm.scheme, err)
	}
}

func TestGuessedAnswersCannotBeConfirmedWithoutNonce(t *testing.T) {
	_, commit, err := CommitHeldout(guessable())
	if err != nil {
		t.Fatal(err)
	}
	cm, _ := parseCommitment(commit)
	canon, err := canonicalAnswers(guessable())
	if err != nil {
		t.Fatal(err)
	}
	// An attacker who guesses every answer correctly still cannot match the
	// digest: no unsalted form, and no all-zero or empty nonce, reproduces it.
	sum := sha256.Sum256(canon)
	candidates := []string{
		sha256Digest(canon),
		"sha256:" + hex.EncodeToString(sum[:]),
		saltedDigest(nil, canon),
		saltedDigest(make([]byte, MinNonceBytes), canon),
		sha256Digest([]byte(`{"answer":"12","task_id":"h01"}` + "\n")),
	}
	for _, c := range candidates {
		if c == cm.digest {
			t.Fatalf("guess %s confirmed against the commitment", c)
		}
	}
}

func TestRevealWithWrongNonceFails(t *testing.T) {
	reveal, commit, err := CommitHeldout(guessable())
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitN(reveal, []byte("\n"), 2)
	other := []byte(`{"nonce":"` + strings.Repeat("ab", MinNonceBytes) + `"}` + "\n")
	if err := VerifyCommitment(commit, append(other, lines[1]...)); !errors.Is(err, ErrCommitment) {
		t.Errorf("wrong nonce: got %v, want ErrCommitment", err)
	}
	short := []byte(`{"nonce":"abcd"}` + "\n")
	if err := VerifyCommitment(commit, append(short, lines[1]...)); !errors.Is(err, ErrCommitment) {
		t.Errorf("short nonce: got %v, want ErrCommitment", err)
	}
	if err := VerifyCommitment(commit, lines[1]); !errors.Is(err, ErrCommitment) {
		t.Errorf("missing nonce: got %v, want ErrCommitment", err)
	}
	changed := bytes.Replace(reveal, []byte(`"answer":"yes"`), []byte(`"answer":"no"`), 1)
	if err := VerifyCommitment(commit, changed); !errors.Is(err, ErrCommitment) {
		t.Errorf("changed answer: got %v, want ErrCommitment", err)
	}
}

func TestNonceIsRandomPerCommitment(t *testing.T) {
	a, ca, _ := CommitHeldout(guessable())
	b, cb, _ := CommitHeldout(guessable())
	if bytes.Equal(a, b) || bytes.Equal(ca, cb) {
		t.Fatal("two commitments to the same answers must differ")
	}
}

func TestUnsaltedCommitmentIsReadAndMarkedCompromised(t *testing.T) {
	body := []byte("{\"answer\":\"x\",\"task_id\":\"h01\"}\n")
	commit := []byte(sha256Digest(body) + "  held-out answers\n")
	cm, err := parseCommitment(commit)
	if err != nil || cm.scheme != CommitmentUnsalted {
		t.Fatalf("scheme %q err %v", cm.scheme, err)
	}
	if !strings.Contains(CommitmentUnsalted, "compromised") {
		t.Fatal("v1 scheme label must say compromised")
	}
	if err := VerifyCommitment(commit, body); err != nil {
		t.Errorf("v1 history must still verify: %v", err)
	}
	// And v1 is exactly what the salted scheme fixes: the guess confirms.
	if sha256Digest(body) != cm.digest {
		t.Error("expected the unsalted guess to confirm")
	}
}

func TestLoadHeldoutAnswersSaltedAndCampaignScheme(t *testing.T) {
	camp := copyTree(t, committedCampaign)
	c0, err := LoadCampaign(camp)
	if err != nil {
		t.Fatal(err)
	}
	gold := map[string]string{}
	for _, tk := range c0.Splits["heldout"].Tasks {
		gold[tk.TaskID] = "answer-" + tk.TaskID
	}
	reveal, commit, err := CommitHeldout(gold)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(camp, CommitmentFile), commit)
	sealCampaign(t, camp, "")
	c, err := LoadCampaign(camp)
	if err != nil {
		t.Fatal(err)
	}
	if c.CommitmentScheme != CommitmentSalted {
		t.Fatalf("scheme %q", c.CommitmentScheme)
	}
	path := filepath.Join(t.TempDir(), "reveal.jsonl")
	mustWrite(t, path, reveal)
	ans, raw, err := c.LoadHeldoutAnswers(path)
	if err != nil {
		t.Fatalf("reveal: %v", err)
	}
	if len(ans) != len(gold) || !bytes.Equal(raw, reveal) {
		t.Fatal("answers or raw bytes differ from the reveal")
	}
	mustWrite(t, path, bytes.Replace(reveal, []byte(`{"nonce":"`), []byte(`{"nonce":"00`), 1))
	if _, _, err := c.LoadHeldoutAnswers(path); !errors.Is(err, ErrCommitment) {
		t.Errorf("wrong nonce: got %v, want ErrCommitment", err)
	}
}

func TestCommittedCampaignUsesSaltedActiveHeldout(t *testing.T) {
	c, err := LoadCampaign(committedCampaign)
	if err != nil {
		t.Fatal(err)
	}
	if c.CommitmentScheme != CommitmentSalted {
		t.Errorf("active held-out commitment is %q, want %q", c.CommitmentScheme, CommitmentSalted)
	}
	if got := c.Manifest.Status["heldout-v1"]; !strings.HasPrefix(got, "compromised") {
		t.Errorf("v1 held-out status %q must be compromised", got)
	}
	old := mustRead(t, filepath.Join(committedCampaign, "heldout-v1-compromised", "commitment.sha256"))
	if cm, err := parseCommitment(old); err != nil || cm.scheme != CommitmentUnsalted {
		t.Errorf("history commitment: scheme %q err %v", cm.scheme, err)
	}
}
