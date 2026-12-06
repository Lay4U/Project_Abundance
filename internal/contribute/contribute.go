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
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/project-abundance/abundance/internal/policy"
	"github.com/project-abundance/abundance/internal/state"
	"github.com/project-abundance/abundance/protocol"
)

// claimSlack is how long a claim outlives the run it announces. A claim is a
// hint that expires, not a lock (DEVELOPMENT.md section 6.3).
const claimSlack = 2 * time.Minute

// stopPoll is how often a running worker checks for a stop request.
const stopPoll = 200 * time.Millisecond

// Failure codes written into result events for runs this node could not finish.
const (
	codeCancelled   = "CANCELLED"
	codeTimeout     = "TIMEOUT"
	codeMemoryLimit = "MEMORY_LIMIT"
)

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

// runResult is what runTask reports back to the session loop.
type runResult struct {
	status      string
	failureCode string
	// skipped is set when the run never started, with the reason.
	skipped string
}

// Contribute runs approved tasks until there is none left, the session time
// limit (consent max_minutes) passes, or a stop request appears. A stop request
// that is already present when Contribute begins is reported and consumed: no
// work runs. A stop request that arrives during a run cancels that worker.
// Contribute returns an error only for storage or signing failures. A failed,
// cancelled or timed-out task is recorded as a failed result.
func (n *Node) Contribute(ctx context.Context) (Summary, error) {
	if !n.Consent.ContributionEnabled {
		return Summary{}, policy.ErrContributionDisabled
	}
	var sum Summary
	if stopRequested(n.DataDir) {
		sum.Stopped = "stop request found before start; nothing ran"
		return sum, consumeStop(n.DataDir)
	}
	session, cancel := context.WithTimeout(ctx, time.Duration(n.Consent.MaxMinutes)*time.Minute)
	defer cancel()

	tried := map[string]bool{}
	for {
		if stopRequested(n.DataDir) {
			sum.Stopped = "stop requested"
			return sum, consumeStop(n.DataDir)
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
		res, err := n.runTask(session, cand)
		if err != nil {
			return sum, err
		}
		if res.skipped != "" {
			sum.Skipped = append(sum.Skipped, fmt.Sprintf("%s: %s", cand.taskID, res.skipped))
			if res.failureCode == codeBudgetExceeded {
				sum.Stopped = "daily paid budget reached"
				return sum, nil
			}
			continue
		}
		sum.Attempted++
		if res.status == "succeeded" {
			sum.Succeeded++
		} else {
			sum.Failed++
		}
		if res.failureCode == codeCancelled {
			sum.Stopped = "stop requested; the running task was cancelled"
			return sum, consumeStop(n.DataDir)
		}
	}
}

// codeBudgetExceeded is the skip reason when today's paid budget cannot cover a reservation.
const codeBudgetExceeded = "BUDGET_EXCEEDED"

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
		creator, refusal, err := n.resolveCreator(ctx, cid)
		if err != nil {
			return candidate{}, false, err
		}
		if refusal != "" {
			sum.Skipped = append(sum.Skipped, fmt.Sprintf("%s: %s", cid, refusal))
			continue
		}
		view, err := state.FromIndex(ctx, n.Index, cid, state.Options{
			ApproveCampaign:  n.Consent.ApprovesCampaign,
			CampaignCreator:  creator,
			TrustedVerifiers: n.Consent.VerifierOperators(),
			Now:              n.now(),
			NetworkID:        n.networkID(),
		})
		if err != nil {
			return candidate{}, false, fmt.Errorf("contribute: deriving campaign state: %w", err)
		}
		for _, t := range view.Tasks {
			if t.State != state.StateAvailable || tried[t.TaskID] {
				continue
			}
			cand, reason := n.prepare(ctx, cid, t.TaskID, creator)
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
func (n *Node) prepare(ctx context.Context, campaignID, taskID, creator string) (candidate, string) {
	create, err := n.findTaskCreate(ctx, campaignID, taskID, creator)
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
	done, err := n.hasOwnResult(ctx, campaignID, taskID)
	if err != nil {
		return candidate{}, err.Error()
	}
	if done {
		return candidate{}, "this node already submitted a result for this task"
	}
	dataset, err := n.Index.ArtifactBytes(ctx, spec.ArtifactHashes[0])
	if err != nil {
		return candidate{}, fmt.Sprintf("input artifact not held locally: %v", err)
	}
	if int64(len(dataset)) > lim.MaxInputBytes {
		return candidate{}, fmt.Sprintf("input is %d bytes, consent limit is %d", len(dataset), lim.MaxInputBytes)
	}
	if int64(len(dataset))+lim.MaxOutputBytes > lim.DiskBytes {
		return candidate{}, fmt.Sprintf("workspace needs %d bytes, consent disk limit is %d", int64(len(dataset))+lim.MaxOutputBytes, lim.DiskBytes)
	}
	job, err := n.buildJob(spec, lim, dataset)
	if err != nil {
		return candidate{}, err.Error()
	}
	return candidate{campaignID: campaignID, taskID: taskID, create: create, spec: spec, lim: lim, dataset: dataset, job: job}, ""
}

// hasOwnResult reports whether this node already submitted a result for the
// task. A restart or a cancel must not produce a second result for it.
func (n *Node) hasOwnResult(ctx context.Context, campaignID, taskID string) (bool, error) {
	events, err := n.Index.EventsByCampaign(ctx, campaignID)
	if err != nil {
		return false, fmt.Errorf("contribute: reading campaign events: %w", err)
	}
	key := n.authorKey()
	for _, e := range events {
		if e.Kind == kindResultSubmit && e.TaskID == taskID && (key == "" || e.AuthorKey == key) {
			return true, nil
		}
	}
	return false, nil
}

// findTaskCreate returns the task.create authored by the campaign creator. A
// task.create from any other key is never a task definition (R2-H #3).
func (n *Node) findTaskCreate(ctx context.Context, campaignID, taskID, creator string) (*protocol.Event, error) {
	events, err := n.Index.EventsByCampaign(ctx, campaignID)
	if err != nil {
		return nil, fmt.Errorf("contribute: reading campaign events: %w", err)
	}
	for _, e := range events {
		if e.Kind == kindTaskCreate && e.TaskID == taskID && e.AuthorKey == creator {
			return e, nil
		}
	}
	return nil, fmt.Errorf("contribute: no task.create from the campaign creator for %s", taskID)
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

// buildJob turns a checked task into a worker job without its budget. The
// budget is set in runTask, after the reservation has been taken. The API key
// is read here and passed only as one environment variable.
func (n *Node) buildJob(spec policy.TaskSpec, lim policy.Limits, dataset []byte) (workerJob, error) {
	config := map[string]any{
		"adapter":    spec.Adapter,
		"allow_paid": spec.Adapter == policy.AdapterOpenAICompatible,
		"timeout_s":  math.Max(1, lim.Runtime.Seconds()-5),
	}
	job := workerJob{
		dataset:        dataset,
		config:         config,
		timeout:        lim.Runtime,
		maxOutputBytes: lim.MaxOutputBytes,
		maxMemoryBytes: int64(lim.MemoryMB) << 20,
	}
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
		secret, err := openAIKey(o)
		if err != nil {
			return workerJob{}, err
		}
		section := map[string]any{
			"base_url":                  o.BaseURL,
			"model":                     o.Model,
			"api_key_env":               workerKeyEnv(o),
			"price_in_micros_per_mtok":  policy.MicrosFromUSD(o.PriceInUSDPerMTok),
			"price_out_micros_per_mtok": policy.MicrosFromUSD(o.PriceOutUSDPerMTok),
		}
		if o.MaxOutputTokens > 0 {
			section["max_output_tokens"] = o.MaxOutputTokens
		}
		config["openai"] = section
		job.env = map[string]string{workerKeyEnv(o): secret}
	}
	return job, nil
}

// openAIKey returns the paid API key from the environment variable or the key
// file named in consent. The value is never logged or put in an argument.
func openAIKey(o *policy.OpenAIConfig) (string, error) {
	if o.APIKeyFile != "" {
		return policy.ReadAPIKeyFile(o.APIKeyFile)
	}
	secret := os.Getenv(o.APIKeyEnv)
	if secret == "" {
		return "", fmt.Errorf("API key environment variable %q is not set", o.APIKeyEnv)
	}
	return secret, nil
}

// workerKeyEnv is the variable name the worker reads the key from. A key file
// is handed over under a fixed name, so the environment never names the file.
func workerKeyEnv(o *policy.OpenAIConfig) string {
	if o.APIKeyFile != "" {
		return workerKeyVar
	}
	return o.APIKeyEnv
}

// workerKeyVar carries a key read from a key file into the worker.
const workerKeyVar = "ABUNDANCE_API_KEY"

// runTask reserves paid budget, claims the task, runs the worker, settles the
// reservation, stores the result artifact and writes result.submitted. Every
// path settles a paid reservation: a run whose outcome cannot be read is
// settled at its full reservation as unknown, never at zero.
func (n *Node) runTask(ctx context.Context, c candidate) (runResult, error) {
	attempt, err := randomHex(16)
	if err != nil {
		return runResult{}, err
	}
	paid := c.spec.Adapter == policy.AdapterOpenAICompatible
	reserved := int64(0)
	if paid {
		reserved = c.lim.APICostMicros
		before, err := reserveSpend(n.DataDir, n.now(), attempt, reserved, policy.MicrosFromUSD(n.Consent.DailyAPIUSD),
			n.now().Add(c.lim.Runtime+claimSlack))
		if errors.Is(err, ErrBudgetExceeded) {
			return runResult{skipped: err.Error(), failureCode: codeBudgetExceeded}, nil
		}
		if err != nil {
			return runResult{}, err
		}
		c.job.config["spent_micros"] = before
		c.job.config["budget_micros"] = before + reserved
	} else {
		c.job.config["spent_micros"] = int64(0)
		c.job.config["budget_micros"] = int64(0)
	}

	settled := !paid
	settle := func(spent, unknown int64) error {
		if settled {
			return nil
		}
		settled = true
		return settleSpend(n.DataDir, n.now(), attempt, spent, unknown)
	}
	// Any early return before the outcome is known settles the whole reservation as unknown.
	defer func() { _ = settle(reserved, reserved) }()

	expires := protocol.Timestamp(n.now().Add(c.lim.Runtime + claimSlack))
	claim, err := n.emit(ctx, kindTaskClaim, c.campaignID, c.taskID, []string{c.create.EventID}, map[string]any{
		"attempt_id": attempt,
		"expires_at": expires,
	})
	if err != nil {
		return runResult{}, err
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	watchDone := make(chan struct{})
	defer close(watchDone)
	go n.watchStop(cancelRun, watchDone)

	out := n.outcome(runCtx, c)
	if err := settle(out.spent, out.unknown); err != nil {
		return runResult{}, err
	}
	if err := n.writeRunMetadata(attempt, c, out); err != nil {
		return runResult{}, err
	}
	artifactHash, err := n.Index.PutArtifact(ctx, out.artifact)
	if err != nil {
		return runResult{}, fmt.Errorf("contribute: storing result artifact: %w", err)
	}

	payload := map[string]any{
		"attempt_id":      attempt,
		"status":          out.status,
		"executor":        c.spec.Executor,
		"executor_sha256": c.spec.ExecutorSHA256,
		"adapter":         c.spec.Adapter,
		// Self-declared label for the executor's operator; verification compares it with verifiers.
		"operator_id":         n.OperatorID,
		"artifact_manifest":   protocol.Ref(artifactHash),
		"total":               out.total,
		"completed":           out.completed,
		"correct":             out.correct,
		"score_ppm":           out.scorePPM,
		"cost_spent_micros":   out.spent,
		"cost_unknown_micros": out.unknown,
		// API cost is 0 for a local model and is never an estimate of electricity.
		"api_cost_micros": out.spent,
		"energy_measured": false,
		"energy_joules":   nil,
	}
	if out.failureCode != "" {
		payload["failure_code"] = out.failureCode
	}
	if _, err := n.emit(ctx, kindResultSubmit, c.campaignID, c.taskID, []string{claim.EventID}, payload); err != nil {
		return runResult{}, err
	}
	return runResult{status: out.status, failureCode: out.failureCode}, nil
}

// localRunRecord is the unsigned local run metadata of one attempt. It is written
// under the node's data directory and never published or hashed.
type localRunRecord struct {
	Schema     string      `json:"schema"`
	AttemptID  string      `json:"attempt_id"`
	CampaignID string      `json:"campaign_id"`
	TaskID     string      `json:"task_id"`
	Status     string      `json:"status"`
	Failure    string      `json:"failure_code,omitempty"`
	Host       string      `json:"host"`
	Run        RunMetadata `json:"run"`
}

// writeRunMetadata stores the run-environment facts of one attempt locally. These
// facts stay out of the hashed result and the signed event by design.
func (n *Node) writeRunMetadata(attempt string, c candidate, out runOutcome) error {
	dir := filepath.Join(n.DataDir, "run-metadata")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("contribute: run metadata directory: %w", err)
	}
	rec := localRunRecord{
		Schema:     "abundance-local-run-record/1",
		AttemptID:  attempt,
		CampaignID: c.campaignID,
		TaskID:     c.taskID,
		Status:     out.status,
		Failure:    out.failureCode,
		Host:       runtime.GOOS + "/" + runtime.GOARCH,
		Run:        out.run,
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("contribute: encoding run metadata: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, attempt+".json"), raw, 0o600); err != nil {
		return fmt.Errorf("contribute: writing run metadata: %w", err)
	}
	return nil
}

// watchStop cancels the run when a stop request appears, and returns when the run ends.
func (n *Node) watchStop(cancel context.CancelFunc, done <-chan struct{}) {
	ticker := time.NewTicker(stopPoll)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if stopRequested(n.DataDir) {
				cancel()
				return
			}
		}
	}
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
	// run is the unsigned run metadata of a finished run (zero for a failed one).
	run RunMetadata
}

// outcome runs the worker and converts whatever happened into a result. For a
// paid adapter, a run that did not finish cleanly is charged at the whole
// reservation, all of it unknown.
func (n *Node) outcome(ctx context.Context, c candidate) runOutcome {
	reserved := int64(0)
	if c.spec.Adapter == policy.AdapterOpenAICompatible {
		reserved = c.lim.APICostMicros
	}
	res, raw, err := runWorker(ctx, n.Worker, c.job)
	n.lastWorkerErr = err // local diagnostics only; already scrubbed of job secrets, never published
	if err != nil {
		code := "WORKER_ERROR"
		switch {
		case errors.Is(err, ErrWorkerTimeout):
			code = codeTimeout
		case errors.Is(err, ErrWorkerCancelled):
			code = codeCancelled
		case errors.Is(err, ErrOutputTooLarge):
			code = "OUTPUT_TOO_LARGE"
		case errors.Is(err, ErrWorkerMemoryLimit):
			code = codeMemoryLimit
		}
		return failedOutcome(code, c, reserved)
	}
	if holdsSecret(raw, c.job.secrets()...) {
		return failedOutcome("OUTPUT_BLOCKED", c, reserved)
	}
	if err := checkResult(res, c.spec.ExecutorSHA256, sha256Hex(c.dataset)); err != nil {
		return failedOutcome("RESULT_INTEGRITY", c, reserved)
	}
	return runOutcome{
		status:      res.Status,
		failureCode: res.FailureCode,
		total:       res.Total,
		completed:   res.Completed,
		correct:     res.Correct,
		scorePPM:    res.ScorePPM,
		spent:       res.Run.Cost.SpentMicrosThisRun,
		unknown:     res.Run.Cost.UnknownMicrosThisRun,
		artifact:    raw,
		run:         res.Run,
	}
}

// failedOutcome records a run that did not finish. unknownPaid is the paid
// reservation that must be treated as spent with an unknown outcome (0 for free adapters).
func failedOutcome(code string, c candidate, unknownPaid int64) runOutcome {
	artifact, _ := json.Marshal(map[string]any{
		"schema":              "abundance-contribute-failure/1",
		"status":              "failed",
		"failure_code":        code,
		"adapter":             c.spec.Adapter,
		"cost_unknown_micros": unknownPaid,
	})
	return runOutcome{
		status:      "failed",
		failureCode: code,
		spent:       unknownPaid,
		unknown:     unknownPaid,
		artifact:    artifact,
	}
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

// LastWorkerError returns the error of the most recent worker run, or nil. It is
// local diagnostic state (secrets scrubbed) and is never written to events.
func (n *Node) LastWorkerError() error { return n.lastWorkerErr }

// resolveCreator returns the creator key this node trusts for an approved
// campaign. A creator bound in consent is used as is. An id-only (legacy)
// approval is bound to the creator found in the local index when exactly one
// key authored a campaign.create for that id, and the binding is saved; with
// more than one key it refuses with a message, because the id alone no longer
// says whose campaign this node approved. A refusal is not an error.
func (n *Node) resolveCreator(ctx context.Context, campaignID string) (creator, refusal string, err error) {
	if key, ok := n.Consent.ApprovedCreator(campaignID); ok {
		return key, "", nil
	}
	events, err := n.Index.EventsByCampaign(ctx, campaignID)
	if err != nil {
		return "", "", fmt.Errorf("contribute: reading campaign events: %w", err)
	}
	keys := map[string]bool{}
	for _, e := range events {
		if e.Kind == kindCampaignCreate {
			keys[e.AuthorKey] = true
		}
	}
	switch len(keys) {
	case 0:
		return "", "approved by id but no campaign.create is held yet", nil
	case 1:
		for k := range keys {
			creator = k
		}
		bound := n.Consent.WithCreator(campaignID, creator)
		if err := policy.Save(n.DataDir, bound); err != nil {
			return "", "", fmt.Errorf("contribute: saving creator binding: %w", err)
		}
		n.Consent = bound
		return creator, "", nil
	default:
		list := make([]string, 0, len(keys))
		for k := range keys {
			list = append(list, k)
		}
		sort.Strings(list)
		return "", fmt.Sprintf("approved by id only, but %d different keys published a campaign.create for it (%s); "+
			"refusing to guess whose campaign you approved. Run: abundance consent set --approve-creator %s=<creator key>",
			len(list), strings.Join(list, ", "), campaignID), nil
	}
}
