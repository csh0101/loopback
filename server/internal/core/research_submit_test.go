package core

import (
	"context"
	"errors"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

type recordingResearchValidator struct {
	calls int
	fail  bool
}

func (r *recordingResearchValidator) Validate(context.Context, store.WriteTx, ResearchSubmission) error {
	r.calls++
	if r.fail {
		return protocol.NewError(protocol.CodeArtifactInvalid, "").WithDetail(protocol.DetailReason, protocol.ArtifactReasonCitationsMissing)
	}
	return nil
}

func TestAM041ResearchSubmitValidationOrder(t *testing.T) {
	e := newP3(t)
	ctx := context.Background()
	validator := &recordingResearchValidator{fail: true}
	e.c.ResearchArtifacts = validator
	// 冒号后为空也不是有效的未验证项行。
	if researchHasUnverifiedLine("未验证项：") {
		t.Fatal("empty unverified content accepted")
	}
	now := e.clk.Now()
	var item *store.Item
	var lease string
	e.write(func(tx store.WriteTx) error {
		sourceID := protocol.SourceIDFolo
		alpha := e.ids["alpha"]
		candidateID := "rc_01JDQ80GGGGGGGGGGGGGGGGGGG"
		item = &store.Item{Kind: protocol.KindTask, State: protocol.StateInProgress, Title: "研究提交",
			Origin: protocol.Origin{SourceID: &sourceID, SourceType: protocol.SourceTypeFolo, ChannelLabel: "Folo",
				Ref: &protocol.OriginRef{Key: &candidateID}, Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner, ReceivedAt: protocol.NewTime(now)},
			AssigneeClientID: &alpha, HolderClientID: &alpha, ResearchJSON: []byte(`{"schema_version":1,"question":"q","decision":"d","skill":"deep-research-memo","external_sources":true,"candidate_id":"rc_01JDQ80GGGGGGGGGGGGGGGGGGG","sources":[],"sources_omitted":0}`),
			Round: 1, CreatedAt: now, UpdatedAt: now, StateEnteredAt: now, GroupEnteredAt: now, Version: 1}
		if err := tx.InsertItem(item); err != nil {
			return err
		}
		var err error
		lease, err = e.c.Leases.Issue(ctx, tx, item, e.ids["alpha"])
		if err != nil {
			return err
		}
		return tx.UpdateItem(item)
	})
	p := e.agent("alpha")
	p.Features = []string{protocol.FeatureResearch}
	err := e.try(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Submit(ctx, tx, p, &protocol.TasksSubmitParams{TaskID: item.ID(), Lease: lease, Summary: "没有未验证项行"})
		return err
	})
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeBadRequest || pe.Details[protocol.DetailField] != "summary" || validator.calls != 0 {
		t.Fatalf("missing unverified line: err=%v, validator calls=%d", err, validator.calls)
	}
	err = e.try(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Submit(ctx, tx, p, &protocol.TasksSubmitParams{TaskID: item.ID(), Lease: lease, Summary: "未验证项：无"})
		return err
	})
	if !errors.As(err, &pe) || pe.Code != protocol.CodeArtifactInvalid || pe.Details[protocol.DetailReason] != protocol.ArtifactReasonCitationsMissing || validator.calls != 1 {
		t.Fatalf("validator failure: err=%v, calls=%d", err, validator.calls)
	}
	e.read(func(tx store.ReadTx) error {
		subs, err := tx.Submissions(item.Seq, 0)
		if err != nil || len(subs) != 0 {
			t.Fatalf("failed validation created submissions: %+v, %v", subs, err)
		}
		return nil
	})
	validator.fail = false
	if err := e.try(func(tx store.WriteTx) error {
		_, err := e.c.Transitions.Submit(ctx, tx, p, &protocol.TasksSubmitParams{TaskID: item.ID(), Lease: lease, Summary: "未验证项：无"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.read(func(tx store.ReadTx) error {
		updated, err := tx.Item(item.Seq)
		if err != nil || updated.State != protocol.StateAwaitingReview || validator.calls != 2 {
			t.Fatalf("successful submit state=%s, calls=%d, err=%v", updated.State, validator.calls, err)
		}
		return nil
	})
}
