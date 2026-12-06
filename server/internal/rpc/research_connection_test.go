package rpc

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func TestAM041ResearchConnectionCapabilitiesAndFiltering(t *testing.T) {
	e := newP13(t, nil)
	e.c.Config.ResearchMaxSourcesPerTask = 20
	ctx := context.Background()
	e.write(func(tx store.WriteTx) error {
		if err := e.c.Sources.EnsureBuiltin(ctx, tx); err != nil {
			return err
		}
		cl, err := tx.Client(e.ids["alpha"])
		if err != nil {
			return err
		}
		cl.TokenHash = core.HashSecret(agentToken)
		return tx.UpdateClient(cl)
	})
	now := e.clk.Now()
	candidate := &store.ResearchCandidate{ID: "rc_01JDQ80GGGGGGGGGGGGGGGGGGG", State: store.ResearchCandidateNew,
		Title: "候选", Version: 1, FirstSeenAt: now, LastAddedAt: now}
	e.write(func(tx store.WriteTx) error {
		rt := tx.(store.ResearchWriteTx)
		if err := rt.InsertResearchCandidate(candidate); err != nil {
			return err
		}
		return rt.InsertResearchFavorite(&store.ResearchFavorite{ID: "fav_01JDQ80GGGGGGGGGGGGGGGGGGG",
			CandidateSeq: candidate.Seq, Ord: 1, FoloRef: "ref_1", DedupKey: "ref_1", Title: "收藏", FavoritedAt: now, ReceivedAt: now})
	})

	legacy := e.dial()
	defer legacy.c.Close()
	mustCode(t, legacy.call(uiToken, protocol.MethodResearchList, protocol.ResearchListParams{}), protocol.CodeMethodNotFound)
	mustCode(t, legacy.call(uiToken, protocol.MethodResearchLaunch, map[string]any{
		"candidate_id": "", "expected_version": 0, "question": "", "decision": "",
		"assign_to": map[string]any{"kind": "agent", "client_id": ""}, "skill": "",
	}), protocol.CodeMethodNotFound)
	var legacyStatus protocol.StatusResult
	if r := legacy.call(uiToken, protocol.MethodStatus, protocol.StatusParams{}); !r.OK {
		t.Fatal(r.Error)
	} else if err := protocol.DecodeWire(r.Result, &legacyStatus); err != nil {
		t.Fatal(err)
	}
	for _, source := range *legacyStatus.Sources {
		if source.ID == protocol.SourceIDFolo {
			t.Fatal("legacy status leaked src_folo")
		}
	}

	declared := e.dial()
	defer declared.c.Close()
	hello := declared.call(uiToken, protocol.MethodHello, protocol.HelloParams{Client: protocol.HelloClient{Kind: "app", Version: "test", Features: []string{protocol.FeatureResearch}}})
	if !hello.OK {
		t.Fatal(hello.Error)
	}
	var helloResult protocol.HelloResult
	if err := protocol.DecodeWire(hello.Result, &helloResult); err != nil {
		t.Fatal(err)
	}
	if len(helloResult.Features) != 1 || helloResult.Features[0] != protocol.FeatureResearch {
		t.Fatalf("hello features = %v", helloResult.Features)
	}
	var list protocol.ResearchListResult
	if r := declared.call(uiToken, protocol.MethodResearchList, protocol.ResearchListParams{}); !r.OK {
		t.Fatal(r.Error)
	} else if err := protocol.DecodeWire(r.Result, &list); err != nil {
		t.Fatal(err)
	}
	if list.TotalCount != 1 || len(*list.Candidates) != 1 || (*list.Candidates)[0].FavoriteCount != 1 {
		t.Fatalf("research.list = %+v", list)
	}

	launch := protocol.ResearchLaunchParams{CandidateID: candidate.ID, ExpectedVersion: protocol.Ptr(int64(1)),
		Question: "研究问题", Decision: "做决定", AssignTo: protocol.AssignTo{Kind: protocol.AssignToAgent, ClientID: protocol.Ptr(e.ids["alpha"])},
		Skill: protocol.ResearchSkillDeepMemo, ExternalSources: protocol.Ptr(true), AcknowledgeSourceLimit: protocol.Ptr(true)}
	var launched protocol.ResearchLaunchResult
	if r := declared.call(uiToken, protocol.MethodResearchLaunch, launch); !r.OK {
		t.Fatal(r.Error)
	} else if err := protocol.DecodeWire(r.Result, &launched); err != nil {
		t.Fatal(err)
	}
	if launched.ItemID == "" {
		t.Fatal("empty launched item")
	}
	var item protocol.ItemsGetResult
	if r := declared.call(uiToken, protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: launched.ItemID}); !r.OK {
		t.Fatal(r.Error)
	} else if err := protocol.DecodeWire(r.Result, &item); err != nil {
		t.Fatal(err)
	}
	if item.Item.Research == nil || item.Item.Research.Question != "研究问题" {
		t.Fatalf("research item = %+v", item.Item)
	}
	mustCode(t, legacy.call(uiToken, protocol.MethodItemsGet, protocol.ItemsGetParams{ItemID: launched.ItemID}), protocol.CodeNotFound)

	agent := e.dial()
	defer agent.c.Close()
	if r := agent.call(agentToken, protocol.MethodHello, protocol.HelloParams{Client: protocol.HelloClient{Kind: "cli", Version: "test", Features: []string{protocol.FeatureResearch}}}); !r.OK {
		t.Fatal(r.Error)
	}
	var task protocol.TasksGetResult
	if r := agent.call(agentToken, protocol.MethodTasksGet, protocol.TasksGetParams{TaskID: launched.ItemID}); !r.OK {
		t.Fatal(r.Error)
	} else if err := protocol.DecodeWire(r.Result, &task); err != nil {
		t.Fatal(err)
	}
	if task.Task.Research == nil || len(task.Task.UntrustedFields) == 0 || task.Task.UntrustedFields[0] != protocol.UntrustedResearchSources {
		t.Fatalf("agent task research = %+v", task.Task)
	}
	var legacyTasks protocol.TasksListResult
	if r := e.dial().call(agentToken, protocol.MethodTasksList, protocol.TasksListParams{Scope: protocol.ScopeAll}); !r.OK {
		t.Fatal(r.Error)
	} else if err := protocol.DecodeWire(r.Result, &legacyTasks); err != nil {
		t.Fatal(err)
	}
	for _, task := range legacyTasks.Tasks {
		if task.ID == launched.ItemID {
			t.Fatal("legacy tasks.list leaked research item")
		}
	}
	var declaredTasks protocol.TasksListResult
	if r := agent.call(agentToken, protocol.MethodTasksList, protocol.TasksListParams{Scope: protocol.ScopeAll}); !r.OK {
		t.Fatal(r.Error)
	} else if err := protocol.DecodeWire(r.Result, &declaredTasks); err != nil {
		t.Fatal(err)
	}
	if len(declaredTasks.Tasks) == 0 {
		t.Fatal("declared tasks.list missing research item")
	}

	e.write(func(tx store.WriteTx) error {
		return tx.(store.ResearchWriteTx).InsertResearchCandidate(&store.ResearchCandidate{ID: "rc_01JDQ80HHHHHHHHHHHHHHHHHHH", State: store.ResearchCandidateNew,
			Title: "第二候选", Version: 1, FirstSeenAt: now, LastAddedAt: now})
	})
	legacySnapshot := subscribeSnapshot(t, e, uiToken, nil)
	if legacySnapshot.Meta.ResearchCandidates != nil || len(legacySnapshot.Items) != 0 {
		t.Fatalf("legacy snapshot leaked research: %+v", legacySnapshot)
	}
	declaredSnapshot := subscribeSnapshot(t, e, uiToken, []string{protocol.FeatureResearch})
	if declaredSnapshot.Meta.ResearchCandidates == nil || declaredSnapshot.Meta.ResearchCandidates.TotalCount != 1 || len(declaredSnapshot.Items) != 1 {
		t.Fatalf("declared snapshot = %+v", declaredSnapshot)
	}
	for _, source := range declaredSnapshot.Meta.Sources {
		if source.ID == protocol.SourceIDFolo {
			if source.Routable {
				t.Fatal("src_folo must not be routable")
			}
		}
	}
	_ = time.Second
	_ = context.Background()
	_ = json.Marshal
}

type snapshotResult struct {
	Meta  protocol.SnapshotMetaData
	Items []protocol.ItemView
}

func TestAM041HubSameTargetFollowsLatestQualifiedSubscription(t *testing.T) {
	e := newP13(t, nil)
	legacy := openSubscription(t, e, uiToken, nil)
	defer legacy.c.Close()
	if hubFor(e.c).SameTarget() {
		t.Fatal("legacy-only subscription must not be a combined target")
	}
	declared := openSubscription(t, e, uiToken, []string{protocol.FeatureResearch})
	defer declared.c.Close()
	if !waitForSameTarget(e, true) {
		t.Fatal("latest research subscription should be the combined target")
	}
	legacy2 := openSubscription(t, e, uiToken, nil)
	defer legacy2.c.Close()
	if !waitForSameTarget(e, false) {
		t.Fatal("a newer legacy subscription must separate the targets")
	}
}

func openSubscription(t *testing.T, e *p13Env, token string, features []string) *client {
	t.Helper()
	c := e.dial()
	if features != nil {
		if r := c.call(token, protocol.MethodHello, protocol.HelloParams{Client: protocol.HelloClient{Kind: "app", Version: "test", Features: features}}); !r.OK {
			t.Fatal(r.Error)
		}
	}
	if r := c.call(token, protocol.MethodSubscribe, protocol.SubscribeParams{Features: features}); !r.OK {
		t.Fatal(r.Error)
	}
	for i := 0; i < 32; i++ {
		var event protocol.Event
		if err := json.Unmarshal(c.readLine(), &event); err != nil {
			t.Fatal(err)
		}
		if event.Event == protocol.EventSnapshotEnd {
			return c
		}
	}
	t.Fatal("snapshot.end not found")
	return nil
}

func waitForSameTarget(e *p13Env, want bool) bool {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if hubFor(e.c).SameTarget() == want {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func subscribeSnapshot(t *testing.T, e *p13Env, token string, features []string) snapshotResult {
	t.Helper()
	result := snapshotResult{}
	c := e.dial()
	defer c.c.Close()
	if features != nil {
		if r := c.call(token, protocol.MethodHello, protocol.HelloParams{Client: protocol.HelloClient{Kind: "app", Version: "test", Features: features}}); !r.OK {
			t.Fatal(r.Error)
		}
	}
	if r := c.call(token, protocol.MethodSubscribe, protocol.SubscribeParams{Features: features}); !r.OK {
		t.Fatal(r.Error)
	}
	for i := 0; i < 32; i++ {
		var event protocol.Event
		if err := json.Unmarshal(c.readLine(), &event); err != nil {
			t.Fatal(err)
		}
		if event.Event == protocol.EventSnapshotEnd {
			t.Fatal("snapshot ended without meta")
		}
		if event.Event == protocol.EventSnapshotItems {
			data := new(protocol.SnapshotItemsData)
			if err := protocol.DecodeWire(event.Data, data); err != nil {
				t.Fatal(err)
			}
			result.Items = append(result.Items, data.Items...)
			continue
		}
		if event.Event == protocol.EventSnapshotMeta {
			data := new(protocol.SnapshotMetaData)
			if err := protocol.DecodeWire(event.Data, data); err != nil {
				t.Fatal(err)
			}
			result.Meta = *data
			return result
		}
	}
	t.Fatal("snapshot meta not found")
	return result
}
