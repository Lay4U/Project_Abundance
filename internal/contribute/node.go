// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/project-abundance/abundance/internal/policy"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// Event kinds this package writes. They are the §5.2 spellings in protocol.
const (
	kindCampaignCreate = protocol.KindCampaignCreate
	kindTaskCreate     = protocol.KindTaskCreate
	kindTaskClaim      = protocol.KindTaskClaim
	kindResultSubmit   = protocol.KindResultSubmitted
	kindVerifyReport   = protocol.KindVerifyReport
)

// Signer signs an event with this node's author key. *p2p.Identity satisfies it.
type Signer interface {
	SignEvent(e *protocol.Event) (*protocol.Event, error)
}

// Node is one participant: its index, its signing key, its local consent and
// its worker. Everything a remote event can influence goes through the policy
// checks in internal/policy before it reaches the worker.
type Node struct {
	Index     *store.Index
	Signer    Signer
	DataDir   string
	Consent   policy.Consent
	Worker    WorkerConfig
	NetworkID string
	// Now is the clock used for created_at and expiry. Nil means the wall clock.
	Now func() time.Time
	// OperatorID is the operator label this node declares in its verify.report
	// events. Independence is counted per operator, not per key: two keys with
	// the same label count once, and an empty label leaves the report
	// independence_unconfirmed. The label is a self-declaration, not proof.
	OperatorID string

	// lastWorkerErr is the most recent worker error, kept for local diagnostics.
	lastWorkerErr error
}

func (n *Node) now() time.Time {
	if n.Now != nil {
		return n.Now().UTC()
	}
	return time.Now().UTC()
}

func (n *Node) networkID() string {
	if n.NetworkID != "" {
		return n.NetworkID
	}
	return protocol.DefaultNetworkID
}

// emit signs an event, stores it in the local index and returns it.
func (n *Node) emit(ctx context.Context, kind, campaignID, taskID string, parents []string, payload map[string]any) (*protocol.Event, error) {
	e := &protocol.Event{
		Kind:       kind,
		NetworkID:  n.networkID(),
		CampaignID: campaignID,
		TaskID:     taskID,
		Parents:    parents,
		CreatedAt:  protocol.Timestamp(n.now()),
		Payload:    payload,
	}
	signed, err := n.Signer.SignEvent(e)
	if err != nil {
		return nil, fmt.Errorf("contribute: signing %s: %w", kind, err)
	}
	if _, err := n.Index.Ingest(ctx, signed); err != nil {
		return nil, fmt.Errorf("contribute: storing %s: %w", kind, err)
	}
	return signed, nil
}

// CampaignSpec is what a campaign author publishes: a manifest, one public
// dataset, and the single approved executor the task will run.
type CampaignSpec struct {
	Title          string
	Manifest       []byte
	Dataset        []byte
	Adapter        string
	TaskName       string
	MaxRuntimeSecs int
	// MaxAPICostMicros is the task's paid cap; zero keeps the task free.
	MaxAPICostMicros int64
}

// PublishCampaign stores the manifest and dataset, then writes campaign.create
// and one task.create that names the approved executor by id and sha256.
// It returns the campaign id and the task id.
func PublishCampaign(ctx context.Context, n *Node, spec CampaignSpec) (string, string, error) {
	manifestHash, err := n.Index.PutArtifact(ctx, spec.Manifest)
	if err != nil {
		return "", "", fmt.Errorf("contribute: storing manifest: %w", err)
	}
	datasetHash, err := n.Index.PutArtifact(ctx, spec.Dataset)
	if err != nil {
		return "", "", fmt.Errorf("contribute: storing dataset: %w", err)
	}
	campaignID := protocol.Ref(manifestHash)
	exec, err := policy.ApprovedExecutor(policy.ExactMatchEvalID, policy.ApprovedExecutors()[0].SHA256)
	if err != nil {
		return "", "", err
	}
	campaign, err := n.emit(ctx, kindCampaignCreate, campaignID, "", []string{}, map[string]any{
		"title":             spec.Title,
		"artifact_manifest": protocol.Ref(manifestHash),
	})
	if err != nil {
		return "", "", err
	}
	taskID := protocol.Ref(hashString(campaignID + "/task/" + spec.TaskName))
	_, err = n.emit(ctx, kindTaskCreate, campaignID, taskID, []string{campaign.EventID}, map[string]any{
		"executor":            exec.ID,
		"executor_sha256":     exec.SHA256,
		"adapter":             spec.Adapter,
		"artifact_hashes":     []any{datasetHash},
		"max_runtime_seconds": int64(spec.MaxRuntimeSecs),
		"max_api_cost_micros": spec.MaxAPICostMicros,
	})
	if err != nil {
		return "", "", err
	}
	return campaignID, taskID, nil
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// payloadString reads a string field from an event payload, or "" if absent.
func payloadString(e *protocol.Event, key string) string {
	s, _ := e.Payload[key].(string)
	return s
}
