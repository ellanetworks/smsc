package cluster

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ellanetworks/smsc/internal/db"
	"github.com/ellanetworks/smsc/internal/settings"
	"github.com/hashicorp/raft"
)

type MemberStatus struct {
	NodeID        string    `json:"node_id"`
	Address       string    `json:"address"`
	DiameterLabel string    `json:"diameter_label"`
	DiameterHost  string    `json:"diameter_host"`
	Generated     bool      `json:"label_generated"`
	DisplayName   string    `json:"display_name"`
	Version       string    `json:"version"`
	JoinedAt      time.Time `json:"joined_at"`
	DrainState    string    `json:"drain_state"`
	Suffrage      string    `json:"suffrage"`
	Leader        bool      `json:"leader"`
	Healthy       *bool     `json:"healthy,omitempty"`
	LastContact   string    `json:"last_contact,omitempty"`
	APIAddress    string    `json:"api_address,omitempty"`
	Locked        bool      `json:"locked"`
}

type Status struct {
	NodeID           string         `json:"node_id"`
	ClusterID        string         `json:"cluster_id"`
	Clustered        bool           `json:"clustered"`
	LeaderID         string         `json:"leader_id,omitempty"`
	Term             uint64         `json:"term"`
	AppliedIndex     uint64         `json:"applied_index"`
	CommitIndex      uint64         `json:"commit_index"`
	Schema           int            `json:"schema"`
	Healthy          *bool          `json:"healthy,omitempty"`
	FailureTolerance *int           `json:"failure_tolerance,omitempty"`
	Members          []MemberStatus `json:"members"`
}

func (n *Node) Status(ctx context.Context) (Status, error) {
	st := Status{
		NodeID: n.id, Clustered: n.cfg.clustered(), AppliedIndex: n.db.AppliedIndex(), Schema: n.db.Schema(),
		Members: []MemberStatus{},
	}

	r, _ := n.current()

	var (
		leaderID raft.ServerID
		servers  []raft.Server
	)

	if r != nil {
		_, leaderID = r.LeaderWithID()
		st.LeaderID, st.Term, st.CommitIndex = string(leaderID), r.CurrentTerm(), r.CommitIndex()

		future := r.GetConfiguration()
		if err := future.Error(); err != nil && !errors.Is(err, raft.ErrRaftShutdown) {
			return Status{}, err
		}

		servers = future.Configuration().Servers
	}

	if id, err := n.db.ClusterID(ctx); err == nil {
		st.ClusterID = id
	}

	members, err := n.db.Members(ctx)
	if err != nil {
		return Status{}, err
	}

	s, err := n.db.GetSettings(ctx)
	if err != nil {
		return Status{}, err
	}

	keys, err := n.db.EncryptionKeys(ctx)
	if err != nil {
		return Status{}, err
	}

	h := Health{}

	if r != nil && leaderID != "" {
		if fetched, err := n.leaderHealth(ctx, r); err == nil {
			h = fetched
		}
	}

	if h.Servers != nil {
		st.Healthy, st.FailureTolerance = &h.Healthy, &h.FailureTolerance
	}

	for _, m := range members {
		ms := MemberStatus{
			NodeID: m.NodeID, Address: m.Address, DiameterLabel: m.DiameterLabel,
			DiameterHost: s.Operator.Host(m.DiameterLabel), Generated: m.LabelGenerated, DisplayName: m.DisplayName,
			Version: m.Version, APIAddress: m.APIAddress,
			JoinedAt: m.JoinedAt, DrainState: string(m.DrainState), Suffrage: "none", Leader: m.NodeID == string(leaderID),
		}

		key := m.EncryptionKey
		if m.NodeID == n.id {
			key = n.keyManager.unlockedWith()
		}

		ms.Locked = keys.Initialized() && key == ""

		if i := slices.IndexFunc(servers, func(s raft.Server) bool { return string(s.ID) == m.NodeID }); i >= 0 {
			ms.Suffrage = "voter"
			if servers[i].Suffrage != raft.Voter {
				ms.Suffrage = "nonvoter"
			}
		}

		if i := slices.IndexFunc(h.Servers, func(s ServerHealth) bool { return s.NodeID == m.NodeID }); i >= 0 {
			s := h.Servers[i]
			ms.Healthy, ms.LastContact = &s.Healthy, s.LastContact
		}

		st.Members = append(st.Members, ms)
	}

	return st, nil
}

const (
	CheckMember      = "member"
	CheckInitialized = "initialized"
	CheckLabel       = "diameter_label"
	CheckDrain       = "drain"
	CheckDatabase    = "database"
	CheckLeader      = "leader"
	CheckCluster     = "cluster"
	CheckEncryption  = "encryption"
)

type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func pass(name string) Check {
	return Check{Name: name, OK: true}
}

func fail(name, detail string) Check {
	return Check{Name: name, Detail: detail}
}

func (n *Node) failWith(ctx context.Context, name, detail string, err error) Check {
	n.cfg.Logger.WarnContext(ctx, "readiness check failed: "+detail, slog.String("check", name), slog.Any("error", err))

	return fail(name, detail)
}

func (n *Node) Readiness(ctx context.Context, withCluster bool) []Check {
	if r, _ := n.current(); r == nil {
		checks := []Check{n.checkMember(), n.checkDatabase(ctx)}
		if withCluster {
			checks = append(checks, fail(CheckCluster, ErrRemoved.Error()))
		}

		return checks
	}

	checks := []Check{
		n.checkMember(), n.checkInitialized(ctx), n.checkLabel(ctx), n.checkDrain(ctx), n.checkDatabase(ctx),
		n.checkLeader(), n.checkEncryption(),
	}

	if withCluster {
		checks = append(checks, n.checkCluster())
	}

	return checks
}

func (n *Node) checkMember() Check {
	select {
	case <-n.removed:
		return fail(CheckMember, ErrRemoved.Error())
	default:
	}

	if f := n.Formation(); f.State != FormationMember {
		detail := "the cluster is forming"
		if f.Detail != "" {
			detail += ": " + f.Detail
		}

		return fail(CheckMember, detail)
	}

	return pass(CheckMember)
}

func (n *Node) checkInitialized(ctx context.Context) Check {
	if !n.cfg.clustered() {
		return pass(CheckInitialized)
	}

	users, err := n.db.CountUsers(ctx)

	switch {
	case err != nil:
		return n.failWith(ctx, CheckInitialized, "could not count the users", err)
	case users == 0:
		return fail(CheckInitialized, "not initialized: create the first user on this node, or join it to a cluster")
	}

	return pass(CheckInitialized)
}

func (n *Node) CommittedLabel(ctx context.Context) (string, error) {
	m, err := n.db.Member(ctx, n.id)
	if err != nil {
		return "", err
	}

	if m.DiameterLabel != n.label {
		members, err := n.db.Members(ctx)
		if err != nil {
			return "", err
		}

		for _, other := range members {
			if other.NodeID != n.id && other.DiameterLabel == n.label {
				return "", fmt.Errorf("%w: the Diameter host label %s is member %s's: remove that member, or set another "+
					"diameter.host_label", settings.ErrConflict, n.label, other.NodeID)
			}
		}

		return "", fmt.Errorf("the cluster records the Diameter host label %s for this node, waiting for it to record %s",
			m.DiameterLabel, n.label)
	}

	return m.DiameterLabel, nil
}

func (n *Node) checkLabel(ctx context.Context) Check {
	if _, err := n.CommittedLabel(ctx); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return fail(CheckLabel, "this node is not registered as a cluster member yet")
		}

		return fail(CheckLabel, err.Error())
	}

	return pass(CheckLabel)
}

func (n *Node) checkDrain(ctx context.Context) Check {
	m, err := n.db.Member(ctx, n.id)

	switch {
	case errors.Is(err, db.ErrNotFound):
		return pass(CheckDrain)
	case err != nil:
		return n.failWith(ctx, CheckDrain, "could not read the drain state", err)
	case m.DrainState != db.DrainActive:
		return fail(CheckDrain, "the node is "+string(m.DrainState))
	}

	return pass(CheckDrain)
}

func (n *Node) checkDatabase(ctx context.Context) Check {
	if err := n.db.Ping(ctx); err != nil {
		return n.failWith(ctx, CheckDatabase, "the database does not answer", err)
	}

	return pass(CheckDatabase)
}

func (n *Node) checkLeader() Check {
	if leading, _ := n.Leader(); leading {
		return pass(CheckLeader)
	}

	r, _ := n.current()

	if r.State() == raft.Leader {
		return fail(CheckLeader, "this node leads, but its term is not established yet")
	}

	last := r.LastContact()
	if last.IsZero() {
		return fail(CheckLeader, "no contact with a cluster leader")
	}

	if age := n.cfg.Now().Sub(last); age > 2*n.electionTimeout() {
		return fail(CheckLeader, fmt.Sprintf("no contact with the cluster leader for %s", age.Round(time.Second)))
	}

	return pass(CheckLeader)
}

func (n *Node) checkCluster() Check {
	if !n.cfg.clustered() {
		return pass(CheckCluster)
	}

	if leading, _ := n.Leader(); !leading {
		return fail(CheckCluster, "only the leader sees the health of the voters: "+n.notLeader(context.Background()).Error())
	}

	known, unhealthy := n.health.voters()

	switch {
	case !known:
		return fail(CheckCluster, "the leader has no view of the voters yet")
	case len(unhealthy) > 0:
		return fail(CheckCluster, "unhealthy voters: "+strings.Join(unhealthy, ", "))
	}

	return pass(CheckCluster)
}

func (n *Node) HandOver() error {
	if leading, _ := n.Leader(); !leading {
		return nil
	}

	r, _ := n.current()

	future := r.GetConfiguration()
	if err := future.Error(); err != nil {
		return err
	}

	for _, s := range future.Configuration().Servers {
		if s.Suffrage == raft.Voter && string(s.ID) != n.id && !n.isDraining(s.ID) {
			return r.LeadershipTransferToServer(s.ID, s.Address).Error()
		}
	}

	return nil
}

func (n *Node) RaftLeader() bool {
	r, _ := n.current()

	return r != nil && r.State() == raft.Leader
}

var ErrLastMember = errors.New("the only member of the cluster cannot be drained")

func (n *Node) SetDrainState(ctx context.Context, nodeID string, state db.DrainState) error {
	if state == db.DrainDraining {
		members, err := n.db.Members(ctx)
		if err != nil {
			return err
		}

		if len(members) < 2 {
			return ErrLastMember
		}
	}

	return n.db.SetDrainState(ctx, nodeID, state)
}

func (n *Node) SetDisplayName(ctx context.Context, nodeID, name string) error {
	return n.db.SetDisplayName(ctx, nodeID, name)
}

func (n *Node) DisplayName(ctx context.Context) string {
	m, err := n.db.Member(ctx, n.id)
	if err != nil {
		return ""
	}

	return m.DisplayName
}
