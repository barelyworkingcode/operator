package session

import (
	"context"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/workers"
)

type WorkerStartRequest struct {
	Params          StartParams
	Secrets         []Secret
	Project         string
	Trace           string
	Mode            workers.Mode
	ManagedCheckout bool
	Git             *StartGit
	TailnetKey      string
	TopicNode       string // the node that coordinates Topic; "" when this node does
	Topic           string // the topic whose container the worker joins; "" makes its own
	// Authority is the start caller's own authority, for the brief the node sends on its behalf.
	Authority StartAuthority
}

// StartAuthority is what the node proved about the caller of a start: the stamp a brief it relays carries.
type StartAuthority struct {
	Role    string
	Session string
	Lead    bool
	Topic   string
}

type WorkerStarter interface {
	StartWorker(ctx context.Context, req WorkerStartRequest) (StartResult, error)
}

// TopicContainerReaper destroys the containers of a topic's workers when the topic closes.
type TopicContainerReaper interface {
	ReapTopicContainers(ctx context.Context, topicID string, force bool) (ReapResult, error)
}

// KeptContainer names a container that topic close did not destroy and why.
type KeptContainer struct {
	Host   string `json:"host"`
	Reason string `json:"reason"`
}

// ReapResult names the hosts destroyed and what the close must tell its caller.
type ReapResult struct {
	Removed  []string
	Warnings []string
	Kept     []KeptContainer // local hosts the close kept (unsafe work or failed removal)
	Handled  []string        // every local worker row the call considered, removed or kept
}

// SetTopicContainerReaper is called once before Register.
func (m *Manager) SetTopicContainerReaper(r TopicContainerReaper) { m.topicReaper = r }

// SetPeerWorkerCleaner is called once before Register.
func (m *Manager) SetPeerWorkerCleaner(fn func(host string)) { m.peerWorkerCleaner = fn }

func (m *Manager) cleanPeerWorker(host string) {
	if m.peerWorkerCleaner != nil {
		m.peerWorkerCleaner(host)
	}
}

// SetWorkerStarter is called once before Register.
func (m *Manager) SetWorkerStarter(s WorkerStarter) { m.workerStarter = s }

func (m *Manager) startContainerWorker(ctx context.Context, caller protocol.Caller, trace string, p StartParams, a adapter.Adapter, bound bool, mode workers.Mode) (StartResult, error) {
	if err := m.admitBrief(caller, p, trace); err != nil {
		return StartResult{}, err
	}
	if err := checkAgentStart(p, a); err != nil {
		return StartResult{}, err
	}
	if err := checkSecrets(p.Secrets); err != nil {
		return StartResult{}, err
	}
	if (!bound && p.Workers == "" && len(p.Secrets) > 0) || p.BoundProject != "" || len(p.ConfigValues) > 0 || (p.Tool.Config == "" && len(configSecretValues(p.ConfigSecrets)) > 0) {
		return StartResult{}, badParams("a container worker takes project secrets only")
	}
	req := WorkerStartRequest{Project: p.project, Trace: trace, Mode: mode, ManagedCheckout: p.managedCheckout, Git: p.Git, TailnetKey: p.TailnetKey, Topic: p.TopicRoute}
	if p.Workers != "" {
		for _, sec := range p.Secrets {
			if sec.Deliver != DeliverEnv {
				return StartResult{}, badParams("a secret of a project start must be delivered by environment variable; %q is not", sec.Name)
			}
		}
		req.Secrets = p.Secrets
	}
	p.Secrets, p.ConfigSecrets, p.Git = nil, nil, nil
	p.TailnetKey, p.TopicRoute = "", ""
	p.MCPProject = p.mcpProject // the caller's own mcp_project counts only once start has cleared it
	if p.projectStart {
		p.MCPProject = p.project
	}
	if caller.Remote() && caller.Privileged() {
		req.TopicNode = caller.Node
	}
	if a := m.authorityOf(caller); a != nil {
		req.Authority = StartAuthority{Role: a.Role, Session: a.Session, Topic: a.Topic}
	}
	if caller.Remote() {
		req.Authority.Lead = caller.Lead
	} else {
		req.Authority.Lead = m.leadTopicOf(caller) != ""
	}
	req.Params = p
	return m.workerStarter.StartWorker(ctx, req)
}
