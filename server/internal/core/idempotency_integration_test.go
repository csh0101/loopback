package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/artifacts"
	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/rpc"
	"github.com/csh0101/loopback/server/internal/store"
)

type p08Integration struct {
	c     *core.Core
	agent core.Principal
	dir   string
	ctx   context.Context
}

func p08Setup(t *testing.T) *p08Integration {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	st, err := store.Open(ctx, store.Options{Path: filepath.Join(dir, "loopback.db")})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); st.Close() })
	c := core.New(core.Deps{Store: st, Config: config.Defaults()})
	c.Artifacts = artifacts.New(c, dir)
	now := c.Clock.Now()
	cl := &store.Client{ID: "cli_A", Name: "alpha", Kind: protocol.ClientAgent, State: protocol.ClientApproved, TokenHash: "hash", CredentialGen: 1, CreatedAt: now, ApprovedAt: &now}
	_, err = st.Write(ctx, func(tx store.WriteTx) error {
		if err := tx.InsertClient(cl); err != nil {
			return err
		}
		return tx.UpsertSource(&store.Source{ID: protocol.SourceIDManual, Type: protocol.SourceTypeManual, Status: protocol.SourceOK, StatusSince: now})
	})
	if err != nil {
		t.Fatal(err)
	}
	return &p08Integration{c: c, agent: core.Principal{Role: protocol.RoleAgent, Client: cl}, dir: dir, ctx: ctx}
}

func (e *p08Integration) call(p core.Principal, m protocol.Method, params string, result any) error {
	info := protocol.LookupMethod(m)
	raw := json.RawMessage(params)
	ps, id, err := rpc.DecodeParams(info, raw)
	if err != nil {
		return err
	}
	b, err := rpc.Default.Dispatch(e.ctx, &rpc.Env{Core: e.c, Principal: p, Method: info, RequestID: id, Config: e.c.Config}, ps, raw)
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(b, result)
}

func (e *p08Integration) pool(t *testing.T) {
	t.Helper()
	if err := e.call(core.Principal{Role: protocol.RoleUI}, protocol.MethodItemsCreate, `{"title":"claim me","assign_to":{"kind":"pool"}}`, nil); err != nil {
		t.Fatal(err)
	}
}

func TestP08WaitReplay(t *testing.T) {
	e := p08Setup(t)
	const empty = `{"next":true,"wait_s":1,"request_id":"empty"}`
	noTask := func() {
		t.Helper()
		var pe *protocol.Error
		if err := e.call(e.agent, protocol.MethodTasksClaim, empty, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeNoTaskAvailable {
			t.Fatalf("empty: %v", err)
		}
	}
	noTask()
	type outcome struct {
		res protocol.TaskLeaseResult
		err error
	}
	ch := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		go func() {
			var o outcome
			o.err = e.call(e.agent, protocol.MethodTasksClaim, `{"next":true,"wait_s":10,"request_id":"shared"}`, &o.res)
			ch <- o
		}()
	}
	for core.WaiterCount(e.c.Waits) < 2 {
		select {
		case o := <-ch:
			t.Fatalf("claim returned before item: %v", o.err)
		case <-e.ctx.Done():
			t.Fatal(e.ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	e.pool(t)
	e.pool(t)
	a, b := <-ch, <-ch
	if a.err != nil || b.err != nil || a.res.Task.ID != b.res.Task.ID || a.res.Lease == "" || b.res.Lease == "" || a.res.Lease == b.res.Lease {
		t.Fatalf("claim replay errors %v %v, task ids %q %q, lease rotated %t", a.err, b.err, a.res.Task.ID, b.res.Task.ID, a.res.Lease != b.res.Lease)
	}
	noTask() // A second item is available, so only a recorded final error can pass.
}

func TestP08UndoArtifactFiles(t *testing.T) {
	e := p08Setup(t)
	e.pool(t)
	var claim protocol.TaskLeaseResult
	if err := e.call(e.agent, protocol.MethodTasksClaim, `{"next":true}`, &claim); err != nil {
		t.Fatal(err)
	}
	seq, err := protocol.ParseItemID(claim.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.dir, "artifacts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var version int64
	_, err = e.c.Store.Write(e.ctx, func(tx store.WriteTx) error {
		it, err := tx.Item(seq)
		if err != nil {
			return err
		}
		version = it.Version
		for _, id := range []string{"kept", "deleted"} {
			path := filepath.Join(dir, id)
			if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
				return err
			}
			if err := tx.InsertArtifact(&store.Artifact{ID: id, ItemSeq: seq, Round: it.Round, ClaimGen: it.ClaimGen, UploaderClientID: e.agent.ClientID(), Name: id, Size: 1, StoredPath: path, State: store.ArtifactCommitted, CreatedAt: e.c.Clock.Now()}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ui := core.Principal{Role: protocol.RoleUI}
	params, _ := json.Marshal(protocol.ItemActionParams{ItemID: claim.Task.ID, ExpectedVersion: &version})
	var release protocol.UndoResult
	if err := e.call(ui, protocol.MethodItemsRelease, string(params), &release); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "deleted")); err != nil {
		t.Fatal(err)
	}
	params, _ = json.Marshal(protocol.ItemsUndoParams{UndoToken: release.UndoToken})
	if err := e.call(ui, protocol.MethodItemsUndo, string(params), nil); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Store.Read(e.ctx, func(tx store.ReadTx) error {
		for id, want := range map[string]store.ArtifactState{"kept": store.ArtifactCommitted, "deleted": store.ArtifactOrphaned} {
			a, err := tx.Artifact(id)
			if err != nil {
				return err
			}
			if a.State != want {
				t.Errorf("%s state %s, want %s", id, a.State, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestP08TrackReplayCredentialChange(t *testing.T) {
	for _, state := range []protocol.ClientState{protocol.ClientRemoved, protocol.ClientApproved} {
		t.Run(string(state), func(t *testing.T) {
			e := p08Setup(t)
			const request = `{"title":"tracked","request_id":"track"}`
			var first, replay protocol.TaskLeaseResult
			for _, res := range []*protocol.TaskLeaseResult{&first, &replay} {
				if err := e.call(e.agent, protocol.MethodTasksTrack, request, res); err != nil {
					t.Fatal(err)
				}
			}
			if replay.Lease == "" || replay.Lease == first.Lease || replay.Task.ID != first.Task.ID {
				t.Fatal("track replay did not rotate the lease")
			}
			cl := *e.agent.Client
			cl.State = state
			if state == protocol.ClientApproved {
				cl.CredentialGen++
				cl.TokenHash = "replacement"
			}
			if _, err := e.c.Store.Write(e.ctx, func(tx store.WriteTx) error { return tx.UpdateClient(&cl) }); err != nil {
				t.Fatal(err)
			}
			var pe *protocol.Error
			if err := e.call(e.agent, protocol.MethodTasksTrack, request, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeUnauthenticated {
				t.Fatalf("stale caller: %v", err)
			}
			seq, err := protocol.ParseItemID(first.Task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.c.Store.Read(e.ctx, func(tx store.ReadTx) error {
				l, err := tx.ActiveLease(seq)
				if err == nil && l.LeaseHash != core.HashSecret(replay.Lease) {
					t.Error("rejected replay rotated lease")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
