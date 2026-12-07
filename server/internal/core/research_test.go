package core

import (
	"errors"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// TestAM041ResearchLaunchPrecedence 是 §8.6 唯一登记扩展的表驱动合同骨架。
// 它不读取候选、不建事项；W1 handler 必须复用这一顺序。
func TestAM041ResearchLaunchPrecedence(t *testing.T) {
	base := ResearchLaunchCandidateCheck{
		Exists: true, State: store.ResearchCandidateNew, Version: 3, ExpectedVersion: 3,
		FavoriteCount: 3, MaxSources: 2, AcknowledgeSourceLimit: true,
	}
	for _, tc := range []struct {
		name                         string
		mutate                       func(*ResearchLaunchCandidateCheck)
		code                         protocol.ErrorCode
		field, reason, state, itemID string
	}{
		{name: "not found before source limit and state", mutate: func(in *ResearchLaunchCandidateCheck) {
			in.Exists = false
			in.AcknowledgeSourceLimit = false
			in.State = store.ResearchCandidateIgnored
			in.ExpectedVersion = 2
		}, code: protocol.CodeNotFound},
		{name: "source limit before state and version", mutate: func(in *ResearchLaunchCandidateCheck) {
			in.AcknowledgeSourceLimit = false
			in.State = store.ResearchCandidateIgnored
			in.ExpectedVersion = 2
		}, code: protocol.CodeBadRequest, field: "acknowledge_source_limit", reason: protocol.ResearchReasonSourceLimit},
		{name: "ignored before version", mutate: func(in *ResearchLaunchCandidateCheck) {
			in.State = store.ResearchCandidateIgnored
			in.ExpectedVersion = 2
		}, code: protocol.CodeInvalidState, state: "ignored"},
		{name: "launched carries item id", mutate: func(in *ResearchLaunchCandidateCheck) {
			in.State = store.ResearchCandidateLaunched
			in.ItemID = "task_041"
			in.ExpectedVersion = 2
		}, code: protocol.CodeInvalidState, state: "launched", itemID: "task_041"},
		{name: "version after state", mutate: func(in *ResearchLaunchCandidateCheck) {
			in.ExpectedVersion = 2
		}, code: protocol.CodeVersionConflict},
		{name: "matching acknowledged candidate passes", mutate: func(*ResearchLaunchCandidateCheck) {}},
		{name: "exact limit needs no acknowledgement", mutate: func(in *ResearchLaunchCandidateCheck) {
			in.FavoriteCount = 2
			in.AcknowledgeSourceLimit = false
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.mutate(&in)
			err := CheckResearchLaunchCandidate(in)
			if tc.code == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var pe *protocol.Error
			if !errors.As(err, &pe) || pe.Code != tc.code {
				t.Fatalf("code=%v, want %s (%v)", pe, tc.code, err)
			}
			if got := pe.Details[protocol.DetailField]; tc.field != "" && got != tc.field {
				t.Fatalf("field=%v, want %s", got, tc.field)
			}
			if got := pe.Details[protocol.DetailReason]; tc.reason != "" && got != tc.reason {
				t.Fatalf("reason=%v, want %s", got, tc.reason)
			}
			if got := pe.Details[protocol.DetailState]; tc.state != "" && got != tc.state {
				t.Fatalf("state=%v, want %s", got, tc.state)
			}
			if got := pe.Details[protocol.DetailItemID]; tc.itemID != "" && got != tc.itemID {
				t.Fatalf("item_id=%v, want %s", got, tc.itemID)
			}
		})
	}
}

func TestAM041PrincipalFeaturesAreConnectionScoped(t *testing.T) {
	p := Principal{Features: []string{protocol.FeatureResearch}}
	if !p.HasFeature(protocol.FeatureResearch) {
		t.Fatal("declared connection must have research")
	}
	other := Principal{}
	if other.HasFeature(protocol.FeatureResearch) {
		t.Fatal("zero Principal must not inherit research from another connection")
	}
}
