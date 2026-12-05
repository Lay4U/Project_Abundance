// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"time"

	"github.com/project-abundance/abundance/internal/policy"
	"github.com/project-abundance/abundance/internal/state"
	"github.com/project-abundance/abundance/protocol"
)

// claimSlack is how long a claim outlives the run it announces. A claim is a
// hint that expires, not a lock (DEVELOPMENT.md section 6.3).
const claimSlack = 2 * time.Minute

// Summary reports one `contribute start` session.
type Summary struct {
	Attempted int
	Succeeded int
	Failed    int
	Skipped   []string
	Stopped   string
}

// candidate is one approved, runnable task with everything the worker needs.
type candidate struct {
	campaignID string
	taskID     string
	create     *protocol.Event
	spec       policy.TaskSpec
	lim        policy.Limits
	dataset    []byte
	job        workerJob
}

// Contribute runs approved tasks until there is none left, the session time
// limit (consent max_minutes) passes, or a stop request appears. It returns an
// error only for storage or signing failures. A failed or timed-out task is
// recorded as a failed result, not returned as an error.
func (n *Node) Contribute(ctx context.Context) (Summary, error) {
	if !n.Consent.ContributionEnabled {
		return Summary{}, policy.ErrContributionDisabled
	}
	if err := clearStop(n.DataDir); err != nil {
		return Summary{}, err
	}
	session, cancel := context.WithTimeout(ctx, time.Duration(n.Consent.MaxMinutes)*time.Minute)
	defer cancel()

	var sum Summary
	tried := map[string]bool{}
	for {
		if stopRequested(n.DataDir) {
			sum.Stopped = "stop requested"
			return sum, nil
		}
		if session.Err() != nil {
			if ctx.Err() != nil {
				return sum, ctx.Err()
			}
			sum.Stopped = "session time limit reached"
			return sum, nil
		}
		cand, ok, err := n.nextTask(session, tried, &sum)
		if err != nil {
			return sum, err
		}
		if !ok {
			sum.Stopped = "no approved task available"
			return sum, nil
		}
		tried[cand.taskID] = true
		status, err := n.runTask(session, cand)
		if err != nil {
			return sum, err
		}
		sum.Attempted++
		if status == "succeeded" {
			sum.Succeeded++
		} else {
			sum.Failed++
		}
	}
}

// nextTask finds the first approved, available, runnable task, in stable order.
// Anything that fails the policy checks is recorded in sum.Skipped.
func (n *Node) nextTask(ctx context.Context, tried map[string]bool, sum *Summary) (candidate, bool, error) {
	campaigns, err := n.campaignIDs(ctx)
	if err != nil {
		return candidate{}, false, err
	}
	for _, cid := range campaigns {
		if !n.Consent.ApprovesCampaign(cid) {
			continue
		}
		view, err := state.FromIndex(ctx, n.Index, cid, state.Options{
			ApproveCampaign: n.Consent.ApprovesCampaign,
			Now:             n.now(),
			NetworkID:       n.networkID(),
		})
		if err != nil {
			return candidate{}, false, fmt.Errorf("contribute: deriving campaign state: %w", err)
		}
		for _, t := range view.Tasks {
			if t.State != state.StateAvailable || tried[t.TaskID] {
				continue
			}
			cand, reason := n.prepare(ctx, cid, t.TaskID)
			if reason != "" {
				sum.Skipped = append(sum.Skipped, fmt.Sprintf("%s: %s", t.TaskID, reason))
				tried[t.TaskID] = true
				continue
			}
			return cand, true, nil
		}
	}
	return candidate{}, false, nil
}

// prepare applies every policy check to one task and builds its worker job.
// It returns a non-empty reason instead of an error for anything a remote task
// could legitimately ask for and this node must refuse.
func (n *Node) prepare(ctx context.Context, campaignID, taskID string) (candidate, string) {
	create, err := n.findTaskCreate(ctx, campaignID, taskID)
	if err != nil {
		return candidate{}, err.Error()
	}
	spec, err := policy.ValidateTask(create.Payload)
	if err != nil {
		return candidate{}, err.Error()
	}
	lim, err := policy.EffectiveLimits(n.Consent, spec)
	if err != nil {
		return candidate{}, err.Error()
	}
	dataset, err := n.Index.ArtifactBytes(ctx, spec.ArtifactHashes[0])
	if err != nil {
		return candidate{}, fmt.Sprintf("input artifact not held locally: %v", err)
	}
	spent, err := n.spentToday()
	if err != nil {
		return candidate{}, err.Error()
	}
	job, err := n.buildJob(spec, lim, dataset, spent)
	if err != nil {
		return candidate{}, err.Error()
	}
	return candidate{campaignID: campaignID, taskID: taskID, create: create, spec: spec, lim: lim, dataset: dataset, job: job}, ""
}

func (n *Node) findTaskCreate(ctx context.Context, campaignID, taskID string) (*protocol.Event, error) {
	events, err := n.Index.EventsByCampaign(ctx, campaignID)
	if err != nil {
		return nil, fmt.Errorf("contribute: reading campaign events: %w", err)
	}
	for _, e := range events {
		if e.Kind == kindTaskCreate && e.TaskID == taskID {
			return e, nil
		}
	}
	return nil, fmt.Errorf("contribute: no task.create for %s", taskID)
}

// campaignIDs lists every campaign this index has a campaign.create for, sorted.
func (n *Node) campaignIDs(ctx context.Context) ([]string, error) {
	ids, err := n.Index.HaveIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("contribute: listing events: %w", err)
	}
	events, err := n.Index.Events(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("contribute: reading events: %w", err)
	}
	seen := map[string]bool{}
	var out []string
	for _, e := range events {
		if e.Kind == kindCampaignCreate && !seen[e.CampaignID] {
			seen[e.CampaignID] = true
			out = append(out, e.CampaignID)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (n *Node) spentToday() (int64, error) {
	l, err := loadLedger(n.DataDir, n.now().Format("2006-01-02"))
	if err != nil {
		return 0, err
	}
	return l.SpentMicros, nil
}

// buildJob turns a checked task into a worker job. The paid budget for the run
// is the smaller of the task cap and what remains of today's local daily cap.
// The API key is read here and passed only as that one environment variable.
func (n *Node) buildJob(spec policy.TaskSpec, lim policy.Limits, dataset []byte, spentToday int64) (workerJob, error) {
	budget := spentToday
	if lim.APICostMicros > 0 {
		dailyRoom := policy.MicrosFromUSD(n.Consent.DailyAPIUSD) - spentToday
		budget += min(lim.APICostMicros, max(dailyRoom, 0))
	}
	config := map[string]any{
		"adapter":       spec.Adapter,
		"allow_paid":    spec.Adapter == policy.AdapterOpenAICompatible,
		"budget_micros": budget,
		"spent_micros":  spentToday,
		"timeout_s":     math.Max(1, lim.Runtime.Seconds()-5),
	}
	job := workerJob{dataset: dataset, config: config, timeout: lim.Runtime}
	switch spec.Adapter {
	case policy.AdapterOllama:
		o := n.Consent.Ollama
		if o == nil {
			return workerJob{}, fmt.Errorf("%w: ollama section missing", policy.ErrConsentInvalid)
		}
		section := map[string]any{"base_url": o.BaseURL, "model": o.Model}
		if o.MaxOutputTokens > 0 {
			section["max_output_tokens"] = o.MaxOutputTokens
		}
		config["ollama"] = section
	case policy.AdapterOpenAICompatible:
		o := n.Consent.OpenAI
		if o == nil {
			return workerJob{}, fmt.Errorf("%w: openai section missing", policy.ErrConsentInvalid)
		}
		secret := os.Getenv(o.APIKeyEnv)
		if secret == "" {
			return workerJob{}, fmt.Errorf("API key environment variable %q is not set", o.APIKeyEnv)
		}
		section := map[string]any{
			"base_url":                  o.BaseURL,
			"model":                     o.Model,
			"api_key_env":               o.APIKeyEnv,
			"price_in_micros_per_mtok":  policy.MicrosFromUSD(o.PriceInUSDPerMTok),
			"price_out_micros_per_mtok": policy.MicrosFromUSD(o.PriceOutUSDPerMTok),
		}
		if o.MaxOutputTokens > 0 {
			section["max_output_tokens"] = o.MaxOutputTokens
		}
		config["openai"] = section
		job.env = map[string]string{o.APIKeyEnv: secret}
	}
	return job, nil
}

// runTask claims the task, runs the worker, stores the result artifact and
// writes result.submitted. A worker failure still produces a signed failed
// result that counts any paid spend as unknown.
func (n *Node) runTask(ctx context.Context, c candidate) (string, error) {
	attempt, err := randomHex(16)
	if err != nil {
		return "", err
	}
	expires := protocol.Timestamp(n.now().Add(c.lim.Runtime + claimSlack))
	claim, err := n.emit(ctx, kindTaskClaim, c.campaignID, c.taskID, []string{c.create.EventID}, map[string]any{
		"attempt_id": attempt,
		"expires_at": expires,
	})
	if err != nil {
		return "", err
	}

	out := n.outcome(ctx, c)
	artifactHash, err := n.Index.PutArtifact(ctx, out.artifact)
	if err != nil {
		return "", fmt.Errorf("contribute: storing result artifact: %w", err)
	}
	if err := n.recordSpend(out.spent, out.unknown); err != nil {
		return "", err
	}

	payload := map[string]any{
		"attempt_id":          attempt,
		"status":              out.status,
		"executor":            c.spec.Executor,
		"executor_sha256":     c.spec.ExecutorSHA256,
		"adapter":             c.spec.Adapter,
		"artifact_manifest":   protocol.Ref(artifactHash),
		"total":               out.total,
		"completed":           out.completed,
		"correct":             out.correct,
		"score_ppm":           out.scorePPM,
		"cost_spent_micros":   out.spent,
		"cost_unknown_micros": out.unknown,
	}
	if out.failureCode != "" {
		payload["failure_code"] = out.failureCode
	}
	if _, err := n.emit(ctx, kindResultSubmit, c.campaignID, c.taskID, []string{claim.EventID}, payload); err != nil {
		return "", err
	}
	return out.status, nil
}

// runOutcome is what one worker run produced, in the shape the result event needs.
type runOutcome struct {
	status      string
	failureCode string
	total       int64
	completed   int64
	correct     int64
	scorePPM    int64
	spent       int64
	unknown     int64
	artifact    []byte
}

// outcome runs the worker and converts whatever happened into a result.
func (n *Node) outcome(ctx context.Context, c candidate) runOutcome {
	res, raw, err := runWorker(ctx, n.Worker, c.job)
	if err != nil {
		code := "WORKER_ERROR"
		if errors.Is(err, ErrWorkerTimeout) {
			code = "TIMEOUT"
		}
		// A killed paid run may already have been billed: count the full cap as unknown.
		var unknown int64
		if c.spec.Adapter == policy.AdapterOpenAICompatible {
			unknown = c.lim.APICostMicros
		}
		return failedOutcome(code, c, unknown)
	}
	if err := checkResult(res, c.spec.ExecutorSHA256, sha256Hex(c.dataset)); err != nil {
		return failedOutcome("RESULT_INTEGRITY", c, c.lim.APICostMicros)
	}
	return runOutcome{
		status:      res.Status,
		failureCode: res.FailureCode,
		total:       res.Total,
		completed:   res.Completed,
		correct:     res.Correct,
		scorePPM:    res.ScorePPM,
		spent:       res.Cost.SpentMicrosThisRun,
		unknown:     res.Cost.UnknownMicrosThisRun,
		artifact:    raw,
	}
}

func failedOutcome(code string, c candidate, unknown int64) runOutcome {
	artifact, _ := json.Marshal(map[string]any{
		"schema":              "abundance-contribute-failure/1",
		"status":              "failed",
		"failure_code":        code,
		"adapter":             c.spec.Adapter,
		"cost_unknown_micros": unknown,
	})
	return runOutcome{
		status:      "failed",
		failureCode: code,
		spent:       unknown,
		unknown:     unknown,
		artifact:    artifact,
	}
}

// recordSpend adds one run's spend to today's local ledger.
func (n *Node) recordSpend(spent, unknown int64) error {
	day := n.now().Format("2006-01-02")
	l, err := loadLedger(n.DataDir, day)
	if err != nil {
		return err
	}
	l.SpentMicros += spent
	l.UnknownMicros += unknown
	return saveLedger(n.DataDir, l)
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("contribute: random id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
