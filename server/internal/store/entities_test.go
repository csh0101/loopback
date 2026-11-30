package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
)

func ptr[T any](v T) *T { return &v }

// fullItem 填满 Item 的每个字段，用于往返测试（SPEC §4.1.1）。
func fullItem() *Item {
	it := sampleItem("完整事项")
	it.Kind, it.State = protocol.KindTask, protocol.StateSnoozed
	it.Origin.SenderLabel = ptr("张三")
	it.Origin.URL = ptr("https://example.com/x")
	it.Origin.Ref = &protocol.OriginRef{ChatID: ptr("oc_1"), MessageID: ptr("om_1")}
	it.RefKey = "om_1"
	it.AssigneeClientID, it.HolderClientID, it.ExecutorClientID = ptr("cli_a"), ptr("cli_h"), ptr("cli_h")
	it.LeaseHash = ptr("abcd")
	it.ClaimGen, it.Round = 3, 2
	it.Plan = []protocol.Step{{Index: 0, Title: "一", Status: protocol.StepStatus("done")}, {Index: 1, Title: "二", Status: protocol.StepStatus("doing")}}
	it.ProgressText, it.ProgressAt, it.ProgressRev = "进度", ptr(t0.Add(time.Minute)), 7
	it.ReworkFeedback = ptr("再改改")
	it.Resume = &protocol.Resume{Template: protocol.ResumeTemplate("codex"), SessionID: "s1", Cwd: ptr("/tmp")}
	it.Snooze = &Snooze{Until: ptr(t0.Add(time.Hour)), Option: ptr(protocol.SnoozeOption("1h")), Label: "1 小时后",
		ResumeState: protocol.StateInProgress}
	it.WaitOnLabel = ptr("李四")
	it.Alert = &Alert{Code: protocol.AlertCode("SOURCE_ERROR"), SubjectID: "src_feishu", Message: "m", Affected: []string{"task_001"}}
	it.Tracked, it.RemindedRound = true, 2
	it.ClosedAt, it.CloseReason = ptr(t0.Add(2*time.Hour)), ptr(protocol.CloseReason("accepted"))
	it.Version = 9
	return it
}

// TestEntities_ItemRoundTrip：事项的全部字段写入后原样读回（SPEC §4.1.1）。
func TestEntities_ItemRoundTrip(t *testing.T) {
	st := newStore(t)
	want := fullItem()
	c := mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(want) })
	if want.Seq != 1 || !c.Changes.Items[1] {
		t.Fatalf("seq %d changes %+v", want.Seq, c.Changes)
	}
	mustRead(t, st, func(tx ReadTx) error {
		got, err := tx.Item(1)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(want)
			t.Fatalf("round trip mismatch\n got %s\nwant %s", gj, wj)
		}
		if got.ID() != "task_001" {
			t.Fatalf("id = %s", got.ID())
		}
		byRef, err := tx.ItemByRef("src_manual", "om_1")
		if err != nil || byRef.Seq != 1 {
			t.Fatalf("by ref = %v %v", byRef, err)
		}
		if _, err := tx.ItemByRef("src_manual", ""); !isNotFound(err) {
			t.Fatalf("empty ref err = %v", err)
		}
		if _, err := tx.Item(99); !isNotFound(err) {
			t.Fatalf("missing err = %v", err)
		}
		return nil
	})
	// 清空可选字段后保存，读回也为空。
	mustWrite(t, st, func(tx WriteTx) error {
		it, _ := tx.Item(1)
		it.Snooze, it.Alert, it.Resume, it.ClosedAt, it.CloseReason, it.HolderClientID = nil, nil, nil, nil, nil, nil
		it.Plan = nil
		it.Version++
		return tx.UpdateItem(it)
	})
	mustRead(t, st, func(tx ReadTx) error {
		it, _ := tx.Item(1)
		if it.Snooze != nil || it.Alert != nil || it.Resume != nil || it.ClosedAt != nil || it.HolderClientID != nil ||
			it.Plan != nil || it.Version != 10 || it.Title != "完整事项" {
			t.Fatalf("after update %+v", it)
		}
		return nil
	})
	if _, err := st.Write(context.Background(), func(tx WriteTx) error {
		it := sampleItem("ghost")
		it.Seq = 500
		return tx.UpdateItem(it)
	}); !isNotFound(err) {
		t.Fatalf("update missing err = %v", err)
	}
}

// TestEntities_ItemConstraints：(source, ref_key) 唯一、未解决的系统提醒唯一、序号永不复用（SPEC §5.6、I-10、§4.2）。
func TestEntities_ItemConstraints(t *testing.T) {
	st := newStore(t)
	mk := func(ref string) *Item { it := sampleItem("r"); it.RefKey = ref; return it }
	mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(mk("k1")) })
	if _, err := st.Write(context.Background(), func(tx WriteTx) error { return tx.InsertItem(mk("k1")) }); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("dup ref err = %v", err)
	}
	// 空 ref_key 不参与去重。
	mustWrite(t, st, func(tx WriteTx) error {
		if err := tx.InsertItem(mk("")); err != nil {
			return err
		}
		return tx.InsertItem(mk(""))
	})
	alert := func(state protocol.State) *Item {
		it := sampleItem("alert")
		it.Kind, it.State = protocol.KindAlert, state
		it.Alert = &Alert{Code: "SOURCE_AUTH", SubjectID: "src_feishu", Message: "x"}
		return it
	}
	mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(alert(protocol.StateAlertOpen)) })
	if _, err := st.Write(context.Background(), func(tx WriteTx) error { return tx.InsertItem(alert(protocol.StateAlertOpen)) }); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("dup alert err = %v", err)
	}
	mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(alert(protocol.StateResolved)) })
	// 删除最大的事项后，序号不复用。
	mustWrite(t, st, func(tx WriteTx) error { return tx.DeleteItem(5) })
	if seq := insertItem(t, st, "next"); seq != 6 {
		t.Fatalf("seq reused: %d", seq)
	}
	// 指定序号插入会推进 next_item_seq。
	mustWrite(t, st, func(tx WriteTx) error { it := sampleItem("explicit"); it.Seq = 40; return tx.InsertItem(it) })
	if seq := insertItem(t, st, "after explicit"); seq != 41 {
		t.Fatalf("seq = %d", seq)
	}
}

// TestEntities_ListItems：ListItems 的各个条件与排序（SPEC §6.5.4、§13.4、§18.7）；CountGroups（§6.4）。
func TestEntities_ListItems(t *testing.T) {
	st := newStore(t)
	mustWrite(t, st, func(tx WriteTx) error {
		add := func(f func(*Item)) {
			it := sampleItem("x")
			f(it)
			if err := tx.InsertItem(it); err != nil {
				t.Fatal(err)
			}
		}
		add(func(it *Item) {
			it.Kind, it.State = protocol.KindTask, protocol.StatePending
			it.AssigneeClientID = ptr("cli_a")
		}) // 1
		add(func(it *Item) {
			it.Kind, it.State = protocol.KindTask, protocol.StateInProgress
			it.HolderClientID, it.ExecutorClientID = ptr("cli_b"), ptr("cli_b")
			it.Tracked = true
		}) // 2
		add(func(it *Item) {
			it.State = protocol.StateSnoozed
			it.Snooze = &Snooze{Until: ptr(t0.Add(10 * time.Minute)), Label: "l", ResumeState: protocol.StateTodo}
		}) // 3
		add(func(it *Item) {
			it.State = protocol.StateSnoozed
			it.Snooze = &Snooze{Until: ptr(t0.Add(3 * time.Hour)), Label: "l", ResumeState: protocol.StateTodo}
		}) // 4
		for i := 0; i < 3; i++ { // 5,6,7：done，closed_at 依次 t0+1h, t0+1h, t0+2h
			i := i
			add(func(it *Item) {
				it.State = protocol.StateDone
				ca := t0.Add(time.Duration(1+i/2) * time.Hour)
				it.ClosedAt = &ca
			})
		}
		add(func(it *Item) {
			it.Kind, it.State = protocol.KindWait, protocol.StateWaitingOn
			it.Origin.SourceID = ptr("src_feishu")
		}) // 8
		return nil
	})
	seqs := func(items []*Item) []int64 {
		var out []int64
		for _, it := range items {
			out = append(out, it.Seq)
		}
		return out
	}
	mustRead(t, st, func(tx ReadTx) error {
		cases := []struct {
			q    ItemQuery
			want []int64
		}{
			{ItemQuery{}, []int64{1, 2, 3, 4, 5, 6, 7, 8}},
			{ItemQuery{States: []protocol.State{protocol.StatePending, protocol.StateInProgress}}, []int64{1, 2}},
			{ItemQuery{Kinds: []protocol.Kind{protocol.KindWait}}, []int64{8}},
			{ItemQuery{AssigneeID: "cli_a"}, []int64{1}},
			{ItemQuery{HolderClientID: "cli_b"}, []int64{2}},
			{ItemQuery{ExecutorID: "cli_b"}, []int64{2}},
			{ItemQuery{SourceID: "src_feishu"}, []int64{8}},
			{ItemQuery{Tracked: ptr(true)}, []int64{2}},
			{ItemQuery{SnoozeDueBefore: t0.Add(time.Hour)}, []int64{3}},
			{ItemQuery{ClosedBefore: t0.Add(2 * time.Hour)}, []int64{5, 6}},
			{ItemQuery{States: []protocol.State{protocol.StateDone}, OrderByClosedDesc: true}, []int64{7, 6, 5}},
			{ItemQuery{ArchiveBefore: &protocol.ArchiveCursor{ClosedAt: protocol.NewTime(t0.Add(time.Hour)), Seq: 6}}, []int64{5}},
			{ItemQuery{ArchiveBefore: &protocol.ArchiveCursor{ClosedAt: protocol.NewTime(t0.Add(3 * time.Hour)), Seq: 0}, Limit: 2}, []int64{7, 6}},
			{ItemQuery{Limit: 3}, []int64{1, 2, 3}},
		}
		for i, c := range cases {
			got, err := tx.ListItems(c.q)
			if err != nil {
				t.Fatalf("case %d: %v", i, err)
			}
			if !reflect.DeepEqual(seqs(got), c.want) {
				t.Fatalf("case %d: got %v want %v", i, seqs(got), c.want)
			}
		}
		counts, err := tx.CountGroups()
		if err != nil {
			t.Fatal(err)
		}
		if counts != (protocol.Counts{Need: 0, Pending: 1, Running: 1, Later: 3}) {
			t.Fatalf("counts = %+v", counts)
		}
		return nil
	})
}

// TestEntities_ItemChildren：时间线、问答、提交、租约（SPEC §4.1.3、§4.1.4、§4.1.6、§4.1.7、§5.7）。
func TestEntities_ItemChildren(t *testing.T) {
	st := newStore(t)
	seq := insertItem(t, st, "parent")
	c := mustWrite(t, st, func(tx WriteTx) error {
		for i := 0; i < 2; i++ {
			ev := &TimelineEvent{ItemSeq: seq, At: t0, Actor: "user", Type: protocol.TimelineType("item.created"),
				Text: "创建", Data: protocol.Object{"round": 1}}
			if err := tx.AppendTimeline(ev); err != nil {
				return err
			}
			if ev.Seq != int64(i+1) || ev.Cursor != tx.Cursor() {
				t.Fatalf("timeline seq %d cursor %d", ev.Seq, ev.Cursor)
			}
		}
		ex := &Exchange{ItemSeq: seq, Round: 1, Question: "选哪个？", Choices: []string{"A", "B"}, AskedAt: t0}
		if err := tx.InsertExchange(ex); err != nil {
			return err
		}
		if ex.Seq != 1 {
			t.Fatalf("exchange seq %d", ex.Seq)
		}
		ex.Answer, ex.AnsweredAt = ptr("A"), ptr(t0.Add(time.Minute))
		if err := tx.UpdateExchange(ex); err != nil {
			return err
		}
		if err := tx.InsertExchange(&Exchange{ItemSeq: seq, Round: 2, Question: "q2", AskedAt: t0, Withdrawn: true}); err != nil {
			return err
		}
		for r := 1; r <= 3; r++ {
			if err := tx.InsertSubmission(&Submission{ItemSeq: seq, Round: r, Summary: "s", ArtifactIDs: []string{"art_1"},
				SubmittedAt: t0, SubmittedBy: "cli_a"}); err != nil {
				return err
			}
		}
		if err := tx.InsertLease(&Lease{ItemSeq: seq, ClientID: "cli_a", LeaseHash: "h1", ClaimGen: 1, IssuedAt: t0}); err != nil {
			return err
		}
		return nil
	})
	if !c.Changes.Items[seq] {
		t.Fatal("child writes not marked")
	}
	// 第二个有效租约违反 I-2。
	if _, err := st.Write(context.Background(), func(tx WriteTx) error {
		return tx.InsertLease(&Lease{ItemSeq: seq, ClientID: "cli_b", LeaseHash: "h2", ClaimGen: 2, IssuedAt: t0})
	}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("second active lease err = %v", err)
	}
	// 同轮第二次提交违反 §4.1.4。
	if _, err := st.Write(context.Background(), func(tx WriteTx) error {
		return tx.InsertSubmission(&Submission{ItemSeq: seq, Round: 1, Summary: "dup", SubmittedAt: t0, SubmittedBy: "cli_a"})
	}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("dup submission err = %v", err)
	}
	// 结束旧租约（reissued），签发新租约；再撤销第二个事务追加的时间线。
	c2 := mustWrite(t, st, func(tx WriteTx) error {
		l, err := tx.ActiveLease(seq)
		if err != nil {
			return err
		}
		l.EndedAt, l.EndReason = ptr(t0.Add(time.Minute)), ptr(protocol.LeaseEndReason("reissued"))
		if err := tx.UpdateLease(l); err != nil {
			return err
		}
		if err := tx.InsertLease(&Lease{ItemSeq: seq, ClientID: "cli_a", LeaseHash: "h3", ClaimGen: 1, IssuedAt: t0.Add(time.Minute)}); err != nil {
			return err
		}
		return tx.AppendTimeline(&TimelineEvent{ItemSeq: seq, At: t0, Actor: "system", Type: "task.claimed", Text: "t"})
	})
	mustWrite(t, st, func(tx WriteTx) error { return tx.DeleteTimelineByCursor(seq, c2.Cursor) })
	mustRead(t, st, func(tx ReadTx) error {
		tl, _ := tx.Timeline(seq)
		if len(tl) != 2 || tl[0].Text != "创建" || tl[0].Data["round"] != json.Number("1") {
			t.Fatalf("timeline = %+v", tl)
		}
		all, _ := tx.Exchanges(seq, 0)
		r1, _ := tx.Exchanges(seq, 1)
		if len(all) != 2 || len(r1) != 1 || *r1[0].Answer != "A" || r1[0].AnsweredAt == nil || !all[1].Withdrawn ||
			!reflect.DeepEqual(r1[0].Choices, []string{"A", "B"}) {
			t.Fatalf("exchanges = %+v / %+v", all, r1)
		}
		subs, _ := tx.Submissions(seq, 2)
		if len(subs) != 2 || subs[0].Round != 3 || subs[1].Round != 2 || subs[0].ArtifactIDs[0] != "art_1" {
			t.Fatalf("submissions = %+v", subs)
		}
		if all, _ := tx.Submissions(seq, 0); len(all) != 3 {
			t.Fatalf("all submissions = %d", len(all))
		}
		act, err := tx.ActiveLease(seq)
		if err != nil || act.LeaseHash != "h3" {
			t.Fatalf("active = %+v %v", act, err)
		}
		old, err := tx.LeaseByHash(seq, "h1")
		if err != nil || old.EndReason == nil || *old.EndReason != "reissued" || old.EndedAt == nil {
			t.Fatalf("old lease = %+v %v", old, err)
		}
		ls, _ := tx.LeasesOf(seq, "cli_a")
		if len(ls) != 2 || ls[0].LeaseHash != "h1" {
			t.Fatalf("leases of = %+v", ls)
		}
		if _, err := tx.LeaseByHash(seq, "zz"); !isNotFound(err) {
			t.Fatalf("missing lease err = %v", err)
		}
		return nil
	})
	// 撤销恢复旧租约：先结束新租约，再清空旧租约的 end_reason（§5.7）。
	mustWrite(t, st, func(tx WriteTx) error {
		n, _ := tx.LeaseByHash(seq, "h3")
		n.EndedAt, n.EndReason = ptr(t0), ptr(protocol.LeaseEndReason("released"))
		if err := tx.UpdateLease(n); err != nil {
			return err
		}
		o, _ := tx.LeaseByHash(seq, "h1")
		o.EndedAt, o.EndReason = nil, nil
		return tx.UpdateLease(o)
	})
	mustRead(t, st, func(tx ReadTx) error {
		if act, err := tx.ActiveLease(seq); err != nil || act.LeaseHash != "h1" {
			t.Fatalf("restored = %+v %v", act, err)
		}
		return nil
	})
}

// TestEntities_ArtifactsUploads：成果与上传、配额统计、删除事项时文件进入待删除表（SPEC §4.1.5、§6.5.2、§13.3、§13.4）。
func TestEntities_ArtifactsUploads(t *testing.T) {
	st := newStore(t)
	seq := insertItem(t, st, "with files")
	mustWrite(t, st, func(tx WriteTx) error {
		for i, state := range []ArtifactState{ArtifactCommitted, ArtifactAttached, ArtifactOrphaned, ArtifactUploading} {
			a := &Artifact{ID: "art_" + string(rune('a'+i)), ItemSeq: seq, Round: 1, ClaimGen: 1, UploaderClientID: "cli_a",
				Name: "f.txt", Size: int64(100 * (i + 1)), SHA256: "s", UTI: "public.plain-text", ExecBit: i == 1,
				OpenPolicy: protocol.OpenPolicy("preview"), StoredPath: "/data/artifacts/" + string(rune('a'+i)),
				State: state, CreatedAt: t0.Add(time.Duration(i) * time.Second)}
			if err := tx.InsertArtifact(a); err != nil {
				return err
			}
		}
		for i, committed := range []string{"", "art_a"} {
			if err := tx.InsertUpload(&Upload{ID: "up_" + string(rune('1'+i)), ItemSeq: seq, ClaimGen: 1, ClientID: "cli_a",
				Name: "u", Size: 1000, SHA256: "s", PartPath: "/data/uploads/" + string(rune('1'+i)) + ".part",
				CommittedArtifactID: committed, CreatedAt: t0.Add(time.Duration(i) * time.Hour)}); err != nil {
				return err
			}
		}
		return nil
	})
	mustRead(t, st, func(tx ReadTx) error {
		// 预占 = 未 commit 的上传 1000 + committed 100 + uploading 400。
		if n, err := tx.PendingBytes("cli_a"); err != nil || n != 1500 {
			t.Fatalf("pending = %d %v", n, err)
		}
		if n, _ := tx.PendingBytes("cli_x"); n != 0 {
			t.Fatalf("pending other = %d", n)
		}
		a, err := tx.Artifact("art_b")
		if err != nil || !a.ExecBit || a.State != ArtifactAttached || a.Size != 200 || !a.CreatedAt.Equal(t0.Add(time.Second)) {
			t.Fatalf("artifact = %+v %v", a, err)
		}
		list, _ := tx.ListArtifacts(ArtifactQuery{ItemSeq: seq, States: []ArtifactState{ArtifactCommitted, ArtifactOrphaned}})
		if len(list) != 2 || list[0].ID != "art_a" || list[1].ID != "art_c" {
			t.Fatalf("list = %+v", list)
		}
		ups, _ := tx.ListUploads(t0.Add(30 * time.Minute))
		if len(ups) != 1 || ups[0].ID != "up_1" {
			t.Fatalf("uploads = %+v", ups)
		}
		if all, _ := tx.ListUploads(time.Time{}); len(all) != 2 {
			t.Fatalf("all uploads = %d", len(all))
		}
		return nil
	})
	mustWrite(t, st, func(tx WriteTx) error {
		a, _ := tx.Artifact("art_a")
		a.Missing, a.State = true, ArtifactAttached
		if err := tx.UpdateArtifact(a); err != nil {
			return err
		}
		u, _ := tx.Upload("up_1")
		u.Received = 500
		if err := tx.UpdateUpload(u); err != nil {
			return err
		}
		if err := tx.DeleteArtifact("art_d"); err != nil {
			return err
		}
		return tx.DeleteUpload("up_2")
	})
	mustRead(t, st, func(tx ReadTx) error {
		a, _ := tx.Artifact("art_a")
		u, _ := tx.Upload("up_1")
		if !a.Missing || u.Received != 500 {
			t.Fatalf("updates lost %+v %+v", a, u)
		}
		if _, err := tx.Artifact("art_d"); !isNotFound(err) {
			t.Fatalf("deleted artifact err = %v", err)
		}
		return nil
	})
	c := mustWrite(t, st, func(tx WriteTx) error { return tx.DeleteItem(seq) })
	if !c.Changes.RemovedItems[seq] || c.Changes.Items[seq] {
		t.Fatalf("changes = %+v", c.Changes)
	}
	mustRead(t, st, func(tx ReadTx) error {
		files, _ := tx.PendingFileDeletions()
		want := []string{"/data/artifacts/a", "/data/artifacts/b", "/data/artifacts/c", "/data/uploads/1.part"}
		got := append([]string(nil), files...)
		if !sameSet(got, want) {
			t.Fatalf("pending deletions = %v", files)
		}
		if l, _ := tx.ListArtifacts(ArtifactQuery{}); len(l) != 0 {
			t.Fatalf("artifacts remain %v", l)
		}
		return nil
	})
	mustWrite(t, st, func(tx WriteTx) error {
		if err := tx.QueueFileDeletion("/x"); err != nil {
			return err
		}
		if err := tx.QueueFileDeletion("/x"); err != nil {
			return err
		}
		for _, p := range []string{"/data/artifacts/a", "/data/artifacts/b", "/data/artifacts/c", "/data/uploads/1.part", "/nope"} {
			if err := tx.ClearFileDeletion(p); err != nil {
				return err
			}
		}
		return nil
	})
	mustRead(t, st, func(tx ReadTx) error {
		if files, _ := tx.PendingFileDeletions(); !reflect.DeepEqual(files, []string{"/x"}) {
			t.Fatalf("pending = %v", files)
		}
		return nil
	})
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]int{}
	for _, s := range a {
		m[s]++
	}
	for _, s := range b {
		m[s]--
	}
	for _, v := range m {
		if v != 0 {
			return false
		}
	}
	return true
}

// TestEntities_Clients：客户端往返、同名唯一（pending/approved）、按名字与 token 查找、removed 登记（SPEC §4.1.8、§6.3）。
func TestEntities_Clients(t *testing.T) {
	st := newStore(t)
	mk := func(id, name string, state protocol.ClientState, created time.Time) *Client {
		return &Client{ID: id, Kind: protocol.ClientKind("agent"), Name: name, DisplayName: strings.ToUpper(name), Letter: "A",
			State: state, TokenHash: "tok_" + id, CredentialGen: 1, CreatedAt: created}
	}
	full := mk("cli_1", "alpha", protocol.ClientApproved, t0)
	full.ReissueCodeHash, full.ReissueExpiresAt = ptr("code"), ptr(t0.Add(time.Hour))
	full.ApprovedAt, full.LastSeenAt, full.ClientVersion = ptr(t0), ptr(t0.Add(time.Minute)), "1.0"
	full.OfflineSince, full.OfflineNotified = ptr(t0.Add(2*time.Minute)), true
	c := mustWrite(t, st, func(tx WriteTx) error {
		if err := tx.InsertClient(full); err != nil {
			return err
		}
		return tx.InsertClient(mk("cli_0", "beta", protocol.ClientRejected, t0.Add(-time.Hour)))
	})
	if !c.Changes.Clients["cli_1"] || !c.Changes.Clients["cli_0"] {
		t.Fatalf("changes %+v", c.Changes)
	}
	if _, err := st.Write(context.Background(), func(tx WriteTx) error {
		return tx.InsertClient(mk("cli_2", "alpha", protocol.ClientPending, t0))
	}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("dup name err = %v", err)
	}
	// 被拒绝的名字可以重新注册。
	mustWrite(t, st, func(tx WriteTx) error { return tx.InsertClient(mk("cli_3", "beta", protocol.ClientPending, t0)) })
	mustRead(t, st, func(tx ReadTx) error {
		got, err := tx.Client("cli_1")
		if err != nil || !reflect.DeepEqual(got, full) {
			t.Fatalf("client = %+v %v", got, err)
		}
		if c, _ := tx.ClientByName("beta"); c.ID != "cli_3" {
			t.Fatalf("by name = %s", c.ID)
		}
		if c, _ := tx.ClientByTokenHash("tok_cli_1"); c.ID != "cli_1" {
			t.Fatalf("by token = %s", c.ID)
		}
		if _, err := tx.ClientByTokenHash(""); !isNotFound(err) {
			t.Fatalf("empty token err = %v", err)
		}
		if _, err := tx.ClientByName("gamma"); !isNotFound(err) {
			t.Fatalf("missing name err = %v", err)
		}
		list, _ := tx.ListClients(ClientQuery{States: []protocol.ClientState{protocol.ClientPending, protocol.ClientApproved}})
		if len(list) != 2 || list[0].ID != "cli_1" || list[1].ID != "cli_3" {
			t.Fatalf("list = %+v", list)
		}
		if all, _ := tx.ListClients(ClientQuery{Kinds: []protocol.ClientKind{"agent"}}); len(all) != 3 || all[0].ID != "cli_0" {
			t.Fatalf("all = %+v", all)
		}
		return nil
	})
	c = mustWrite(t, st, func(tx WriteTx) error {
		cl, _ := tx.Client("cli_1")
		cl.State = protocol.ClientRemoved
		return tx.UpdateClient(cl)
	})
	if !c.Changes.RemovedClients["cli_1"] || c.Changes.Clients["cli_1"] {
		t.Fatalf("removed changes %+v", c.Changes)
	}
	// 移除后名字空出，ClientByName 返回最近一条非活跃记录或新注册。
	mustRead(t, st, func(tx ReadTx) error {
		if cl, _ := tx.ClientByName("alpha"); cl.ID != "cli_1" || cl.State != protocol.ClientRemoved {
			t.Fatalf("by name after remove = %+v", cl)
		}
		return nil
	})
	mustWrite(t, st, func(tx WriteTx) error {
		return tx.InsertClient(mk("cli_4", "alpha", protocol.ClientPending, t0.Add(time.Hour)))
	})
	mustRead(t, st, func(tx ReadTx) error {
		if cl, _ := tx.ClientByName("alpha"); cl.ID != "cli_4" {
			t.Fatalf("by name = %s", cl.ID)
		}
		return nil
	})
}

// TestEntities_SourcesRoutesSettings：来源、路由、设置（SPEC §4.1.9、§4.1.10、§14.2）。
func TestEntities_SourcesRoutesSettings(t *testing.T) {
	st := newStore(t)
	src := &Source{ID: "src_feishu", Type: protocol.SourceTypeFeishu, DisplayName: "飞书", Letter: "飞", Status: "unconfigured",
		StatusSince: t0, Config: protocol.Object{"app_id": "cli_x", "n": json.Number("3")}}
	c := mustWrite(t, st, func(tx WriteTx) error {
		if err := tx.UpsertSource(src); err != nil {
			return err
		}
		if err := tx.UpsertSource(&Source{ID: "src_manual", Type: protocol.SourceTypeManual, DisplayName: "快速记录",
			Letter: "记", Status: "ok", StatusSince: t0}); err != nil {
			return err
		}
		for _, r := range []protocol.Route{{SourceID: "src_feishu", ClientID: "cli_b"}, {SourceID: "src_feishu", ClientID: "cli_a"},
			{SourceID: "src_manual", ClientID: "cli_a"}} {
			if err := tx.AddRoute(r); err != nil {
				return err
			}
		}
		return tx.PutSettings(protocol.Settings{"service.accepting": true, "notify.dnd_from": "22:00",
			"notify.offline_alert_minutes": 30})
	})
	if !c.Changes.Sources["src_feishu"] || !c.Changes.Routes || !c.Changes.Settings {
		t.Fatalf("changes = %+v", c.Changes)
	}
	if _, err := st.Write(context.Background(), func(tx WriteTx) error {
		return tx.AddRoute(protocol.Route{SourceID: "src_manual", ClientID: "cli_a"})
	}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("dup route err = %v", err)
	}
	mustWrite(t, st, func(tx WriteTx) error {
		s, _ := tx.Source("src_feishu")
		s.Status, s.StatusMessage, s.LastEventAt = "ok", "已连接", ptr(t0.Add(time.Minute))
		if err := tx.UpsertSource(s); err != nil {
			return err
		}
		return tx.PutSettings(protocol.Settings{"notify.offline_alert_minutes": json.Number("45")})
	})
	mustRead(t, st, func(tx ReadTx) error {
		s, err := tx.Source("src_feishu")
		if err != nil || s.Status != "ok" || s.StatusMessage != "已连接" || s.Config["app_id"] != "cli_x" ||
			s.Config["n"] != json.Number("3") || !s.LastEventAt.Equal(t0.Add(time.Minute)) {
			t.Fatalf("source = %+v %v", s, err)
		}
		if l, _ := tx.ListSources(); len(l) != 2 || l[0].ID != "src_feishu" || l[1].Config == nil {
			t.Fatalf("sources = %+v", l)
		}
		routes, _ := tx.Routes()
		if len(routes) != 3 || routes[0] != (protocol.Route{SourceID: "src_feishu", ClientID: "cli_a"}) {
			t.Fatalf("routes = %v", routes)
		}
		if a, _ := tx.RouteAgents("src_feishu"); !reflect.DeepEqual(a, []string{"cli_a", "cli_b"}) {
			t.Fatalf("route agents = %v", a)
		}
		set, err := tx.Settings()
		if err != nil {
			t.Fatal(err)
		}
		want := protocol.Settings{"service.accepting": true, "notify.dnd_from": "22:00", "notify.offline_alert_minutes": json.Number("45")}
		if !reflect.DeepEqual(set, want) {
			t.Fatalf("settings = %#v", set)
		}
		return nil
	})
	mustWrite(t, st, func(tx WriteTx) error {
		if err := tx.RemoveRoute(protocol.Route{SourceID: "src_feishu", ClientID: "cli_b"}); err != nil {
			return err
		}
		return tx.RemoveRoutesOf("", "cli_a")
	})
	mustRead(t, st, func(tx ReadTx) error {
		if r, _ := tx.Routes(); len(r) != 0 {
			t.Fatalf("routes = %v", r)
		}
		return nil
	})
	if _, err := st.Write(context.Background(), func(tx WriteTx) error {
		return tx.RemoveRoute(protocol.Route{SourceID: "x", ClientID: "y"})
	}); !isNotFound(err) {
		t.Fatalf("remove missing err = %v", err)
	}
	// 空设置表读出空对象（不是 nil 错误）。
	st2 := newStore(t)
	mustRead(t, st2, func(tx ReadTx) error {
		s, err := tx.Settings()
		if err != nil || s == nil || len(s) != 0 {
			t.Fatalf("empty settings = %#v %v", s, err)
		}
		return nil
	})
}

// TestEntities_Misc：Outbound、Undo、幂等、通知意图、agent_events、飞书群索引、活动记录
// （SPEC §4.1.11、§4.1.12、§5.6、§5.7、§6.7、§12、§15）。
func TestEntities_Misc(t *testing.T) {
	st := newStore(t)
	seq := insertItem(t, st, "x")
	c := mustWrite(t, st, func(tx WriteTx) error {
		if err := tx.InsertOutbound(&Outbound{ID: "req1", ItemSeq: seq, Kind: "feishu_reply", TextSHA256: "h",
			State: OutboundPending, CreatedAt: t0, UpdatedAt: t0}); err != nil {
			return err
		}
		if err := tx.InsertUndo(&UndoRecord{Token: "u1", Action: "accept", Payload: json.RawMessage(`{"a":1}`),
			CreatedAt: t0, ExpiresAt: t0.Add(8 * time.Second)}); err != nil {
			return err
		}
		if err := tx.PutIdempotency(&IdempotencyRecord{ClientKey: "ui", RequestID: "r1", Method: protocol.Method("items.accept"),
			ParamsSHA256: "p", Result: json.RawMessage(`{"cursor":2}`), CreatedAt: t0}); err != nil {
			return err
		}
		ins, err := tx.InsertNotifyIntent(&NotifyIntent{ID: "n1", Category: "review", ItemSeq: &seq, CollapseKey: "review:1:1",
			Title: "t", Body: "b", State: IntentPending, CreatedAt: t0})
		if err != nil || !ins {
			t.Fatalf("insert intent %v %v", ins, err)
		}
		ins, err = tx.InsertNotifyIntent(&NotifyIntent{ID: "n2", Category: "review", CollapseKey: "review:1:1",
			Title: "t", Body: "b", State: IntentPending, CreatedAt: t0})
		if err != nil || ins {
			t.Fatalf("dup intent %v %v", ins, err)
		}
		if _, err := tx.InsertNotifyIntent(&NotifyIntent{ID: "n3", Category: "summary", CollapseKey: "digest",
			Title: "t", Body: "b", State: IntentHeldDigest, CreatedAt: t0.Add(time.Minute)}); err != nil {
			return err
		}
		ev := &AgentEvent{ItemSeq: seq, ClientID: "cli_a", Reason: protocol.WaitAnswered, At: t0, Cursor: 999}
		if err := tx.AppendAgentEvent(ev); err != nil {
			return err
		}
		if ev.Cursor != tx.Cursor() {
			t.Fatalf("agent event cursor %d", ev.Cursor)
		}
		if err := tx.UpsertFeishuChat(&FeishuChat{ChatID: "oc_1", Label: "群", WatermarkTime: ptr(t0), WatermarkMessageID: "om_9",
			MsgCount: 3}); err != nil {
			return err
		}
		for i := 0; i < 3; i++ {
			if err := tx.AppendEventLog(t0.Add(time.Duration(i)*time.Second), "line"+string(rune('0'+i))); err != nil {
				return err
			}
		}
		return nil
	})
	if !reflect.DeepEqual(c.Changes.Notifies, []string{"n1"}) || len(c.Changes.AgentEvents) != 1 ||
		c.Changes.AgentEvents[0].Cursor != c.Cursor || len(c.Changes.Log) != 3 || c.Changes.Log[0].Seq != 1 {
		t.Fatalf("changes = %+v", c.Changes)
	}
	if _, err := st.Write(context.Background(), func(tx WriteTx) error {
		return tx.PutIdempotency(&IdempotencyRecord{ClientKey: "ui", RequestID: "r1", Method: "x", ParamsSHA256: "p", CreatedAt: t0})
	}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("dup idempotency err = %v", err)
	}
	c2 := mustWrite(t, st, func(tx WriteTx) error {
		return tx.AppendAgentEvent(&AgentEvent{ItemSeq: seq, ClientID: "cli_a", Reason: protocol.WaitRejected, At: t0})
	})
	mustRead(t, st, func(tx ReadTx) error {
		o, err := tx.Outbound("req1")
		if err != nil || o.State != OutboundPending || o.ProviderMessageID != nil {
			t.Fatalf("outbound %+v %v", o, err)
		}
		if l, _ := tx.ListOutbound(OutboundPending); len(l) != 1 {
			t.Fatalf("list outbound = %d", len(l))
		}
		u, err := tx.Undo("u1")
		if err != nil || string(u.Payload) != `{"a":1}` || !u.ExpiresAt.Equal(t0.Add(8*time.Second)) {
			t.Fatalf("undo %+v %v", u, err)
		}
		r, err := tx.Idempotency("ui", "r1")
		if err != nil || string(r.Result) != `{"cursor":2}` || r.IsError || r.Method != "items.accept" {
			t.Fatalf("idem %+v %v", r, err)
		}
		if _, err := tx.Idempotency("cli_a", "r1"); !isNotFound(err) {
			t.Fatalf("idem other client err = %v", err)
		}
		n, err := tx.NotifyIntent("n1")
		if err != nil || *n.ItemSeq != seq || n.PushedAt != nil {
			t.Fatalf("intent %+v %v", n, err)
		}
		if l, _ := tx.ListNotifyIntents(NotifyQuery{States: []IntentState{IntentPending}}); len(l) != 1 || l[0].ID != "n1" {
			t.Fatalf("intents = %+v", l)
		}
		if l, _ := tx.ListNotifyIntents(NotifyQuery{CreatedBefore: t0.Add(30 * time.Second)}); len(l) != 1 {
			t.Fatalf("intents before = %d", len(l))
		}
		evs, _ := tx.AgentEvents(seq, "cli_a", 0)
		if len(evs) != 2 || evs[0].Cursor != c.Cursor || evs[1].Cursor != c2.Cursor || evs[1].Reason != protocol.WaitRejected {
			t.Fatalf("agent events = %+v", evs)
		}
		if evs, _ := tx.AgentEvents(seq, "cli_a", c.Cursor); len(evs) != 1 {
			t.Fatalf("after cursor = %+v", evs)
		}
		if evs, _ := tx.AgentEvents(seq, "cli_b", 0); len(evs) != 0 {
			t.Fatalf("other agent = %+v", evs)
		}
		ch, err := tx.FeishuChat("oc_1")
		if err != nil || ch.MsgCount != 3 || ch.LabelRefreshedAt != nil || !ch.WatermarkTime.Equal(t0) {
			t.Fatalf("chat %+v %v", ch, err)
		}
		if l, _ := tx.ListFeishuChats(); len(l) != 1 {
			t.Fatal("chats")
		}
		log, _ := tx.EventLog(2)
		if len(log) != 2 || log[0].Text != "line1" || log[1].Text != "line2" {
			t.Fatalf("log = %+v", log)
		}
		return nil
	})
	mustWrite(t, st, func(tx WriteTx) error {
		o, _ := tx.Outbound("req1")
		o.State, o.ProviderMessageID, o.UpdatedAt = OutboundSent, ptr("om_x"), t0.Add(time.Second)
		if err := tx.UpdateOutbound(o); err != nil {
			return err
		}
		n, _ := tx.NotifyIntent("n1")
		n.State, n.PushedAt = IntentPushed, ptr(t0)
		if err := tx.UpdateNotifyIntent(n); err != nil {
			return err
		}
		ch, _ := tx.FeishuChat("oc_1")
		ch.MsgCount = 4
		if err := tx.UpsertFeishuChat(ch); err != nil {
			return err
		}
		return tx.DeleteUndo("u1")
	})
	mustRead(t, st, func(tx ReadTx) error {
		o, _ := tx.Outbound("req1")
		n, _ := tx.NotifyIntent("n1")
		ch, _ := tx.FeishuChat("oc_1")
		if o.State != OutboundSent || *o.ProviderMessageID != "om_x" || n.State != IntentPushed || n.PushedAt == nil || ch.MsgCount != 4 {
			t.Fatalf("updates lost %+v %+v %+v", o, n, ch)
		}
		if _, err := tx.Undo("u1"); !isNotFound(err) {
			t.Fatalf("undo err = %v", err)
		}
		return nil
	})
}

// TestPurge：保留期清理只删到期的 done/resolved（I-9），以及到期的活动记录、幂等、agent_events、撤销、意图（SPEC §13.4、§12.4）。
func TestPurge(t *testing.T) {
	st := newStore(t)
	old, recent := t0.Add(-40*24*time.Hour), t0.Add(-time.Hour)
	mustWrite(t, st, func(tx WriteTx) error {
		alertN := 0
		add := func(state protocol.State, closed *time.Time, files bool) {
			it := sampleItem(string(state))
			it.State, it.ClosedAt, it.StateEnteredAt = state, closed, old
			if state == protocol.StateResolved {
				it.Kind = protocol.KindAlert
				alertN++
				it.Alert = &Alert{Code: "SOURCE_ERROR", SubjectID: "s" + strconv.Itoa(alertN), Message: "m"}
			}
			if err := tx.InsertItem(it); err != nil {
				t.Fatal(err)
			}
			if err := tx.AppendTimeline(&TimelineEvent{ItemSeq: it.Seq, At: t0, Actor: "user", Type: "item.created", Text: "x"}); err != nil {
				t.Fatal(err)
			}
			if err := tx.AppendAgentEvent(&AgentEvent{ItemSeq: it.Seq, ClientID: "cli_a", Reason: protocol.WaitAccepted, At: t0}); err != nil {
				t.Fatal(err)
			}
			if files {
				if err := tx.InsertArtifact(&Artifact{ID: "art_" + string(state), ItemSeq: it.Seq, Round: 1, ClaimGen: 1,
					UploaderClientID: "cli_a", Name: "f", SHA256: "s", UTI: "u", OpenPolicy: "preview",
					StoredPath: "/a/" + string(state), State: ArtifactAttached, CreatedAt: t0}); err != nil {
					t.Fatal(err)
				}
			}
		}
		add(protocol.StateDone, &old, true)         // 1：到期 → 删
		add(protocol.StateDone, &recent, false)     // 2：未到期
		add(protocol.StateTodo, &old, false)        // 3：未闭环，closed_at 再早也不删（I-9）
		add(protocol.StateInProgress, nil, false)   // 4
		add(protocol.StateResolved, &old, false)    // 5：到期 → 删
		add(protocol.StateResolved, ptr(t0), false) // 6：未到期
		for i, at := range []time.Time{old, recent} {
			if err := tx.AppendEventLog(at, "log"); err != nil {
				return err
			}
			if err := tx.PutIdempotency(&IdempotencyRecord{ClientKey: "ui", RequestID: "r" + string(rune('0'+i)), Method: "m",
				ParamsSHA256: "p", CreatedAt: at}); err != nil {
				return err
			}
			if err := tx.InsertUndo(&UndoRecord{Token: "u" + string(rune('0'+i)), Action: "a", CreatedAt: at, ExpiresAt: at}); err != nil {
				return err
			}
		}
		for i := 0; i < 5; i++ {
			at := t0.Add(time.Duration(i) * time.Minute)
			if i == 0 {
				at = old
			}
			if _, err := tx.InsertNotifyIntent(&NotifyIntent{ID: "n" + string(rune('0'+i)), Category: "review",
				CollapseKey: "k" + string(rune('0'+i)), Title: "t", Body: "b", State: IntentAcked, CreatedAt: at}); err != nil {
				return err
			}
		}
		return nil
	})
	var res PurgeResult
	c := mustWrite(t, st, func(tx WriteTx) error {
		var err error
		cut := t0.Add(-24 * time.Hour)
		res, err = tx.Purge(PurgeSpec{DoneClosedBefore: t0.Add(-30 * 24 * time.Hour), ResolvedBefore: t0.Add(-7 * 24 * time.Hour),
			EventLogBefore: t0.Add(-30 * 24 * time.Hour), IdempotencyBefore: cut, AgentEventsBefore: cut,
			UndoExpiredBefore: t0.Add(-time.Minute), NotifyIntentsBefore: t0.Add(-7 * 24 * time.Hour), NotifyIntentsKeepLast: 3})
		return err
	})
	want := PurgeResult{Items: 1, Resolved: 1, EventLog: 1, Idempotency: 1, AgentEvents: 0, Undo: 2, NotifyIntents: 2}
	// agent_events 的 at 都是 t0（未到期），但随事项 1、5 一起删除，不计入 AgentEvents。
	if res != want {
		t.Fatalf("purge = %+v, want %+v", res, want)
	}
	if !c.Changes.RemovedItems[1] || !c.Changes.RemovedItems[5] || len(c.Changes.RemovedItems) != 2 {
		t.Fatalf("removed = %v", c.Changes.RemovedItems)
	}
	mustRead(t, st, func(tx ReadTx) error {
		items, _ := tx.ListItems(ItemQuery{})
		var seqs []int64
		for _, it := range items {
			seqs = append(seqs, it.Seq)
		}
		if !reflect.DeepEqual(seqs, []int64{2, 3, 4, 6}) {
			t.Fatalf("remaining = %v", seqs)
		}
		if tl, _ := tx.Timeline(1); len(tl) != 0 {
			t.Fatal("timeline of purged item remains")
		}
		if f, _ := tx.PendingFileDeletions(); !reflect.DeepEqual(f, []string{"/a/done"}) {
			t.Fatalf("files = %v", f)
		}
		if l, _ := tx.ListNotifyIntents(NotifyQuery{}); len(l) != 3 || l[0].ID != "n2" {
			t.Fatalf("intents = %+v", l)
		}
		return nil
	})
	// 零值的 PurgeSpec 什么都不删。
	mustWrite(t, st, func(tx WriteTx) error {
		r, err := tx.Purge(PurgeSpec{})
		if err != nil || r != (PurgeResult{}) {
			t.Fatalf("empty purge = %+v %v", r, err)
		}
		return nil
	})
}

// TestClearAll：清除全部数据删除事项及相关表，保留客户端、来源、路由、设置、Outbound、Meta；
// Checkpoint 之后数据库文件与 WAL 中检索不到旧标题；备份被清空（SPEC §13.4、D-05 的存储部分）。
func TestClearAll(t *testing.T) {
	dir := testDataDir(t)
	opts := testOptions(dir)
	st := openTest(t, opts)
	marker := "SECRET-TITLE-MARKER-7f3a"
	artifact := filepath.Join(dir, "stored-artifact")
	part := filepath.Join(dir, "upload.part")
	for _, path := range []string{artifact, part} {
		if err := os.WriteFile(path, []byte(marker), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, st, func(tx WriteTx) error {
		for i := 0; i < 30; i++ {
			it := sampleItem(marker)
			it.Summary = strings.Repeat(marker, 5)
			if err := tx.InsertItem(it); err != nil {
				return err
			}
			if err := tx.AppendTimeline(&TimelineEvent{ItemSeq: it.Seq, At: t0, Actor: "user", Type: "item.created", Text: marker}); err != nil {
				return err
			}
		}
		if err := tx.InsertClient(&Client{ID: "cli_1", Kind: "agent", Name: "a", DisplayName: "A", Letter: "A",
			State: protocol.ClientPending, TokenHash: "t", CredentialGen: 1, CreatedAt: t0}); err != nil {
			return err
		}
		if err := tx.UpsertSource(&Source{ID: "src_manual", Type: protocol.SourceTypeManual, DisplayName: "m", Letter: "m",
			Status: "ok", StatusSince: t0}); err != nil {
			return err
		}
		if err := tx.AddRoute(protocol.Route{SourceID: "src_manual", ClientID: "cli_1"}); err != nil {
			return err
		}
		if err := tx.PutSettings(protocol.Settings{"privacy.retention": "30d"}); err != nil {
			return err
		}
		if err := tx.InsertOutbound(&Outbound{ID: "req", ItemSeq: 1, Kind: "feishu_reply", TextSHA256: "h", State: OutboundSent,
			CreatedAt: t0, UpdatedAt: t0}); err != nil {
			return err
		}
		for _, f := range []func() error{
			func() error { return tx.AppendEventLog(t0, marker) },
			func() error {
				return tx.PutIdempotency(&IdempotencyRecord{ClientKey: "ui", RequestID: "r", Method: "m", ParamsSHA256: "p", CreatedAt: t0})
			},
			func() error {
				return tx.InsertUndo(&UndoRecord{Token: "u", Action: "a", CreatedAt: t0, ExpiresAt: t0})
			},
			func() error {
				_, err := tx.InsertNotifyIntent(&NotifyIntent{ID: "n", Category: "review", CollapseKey: "k", Title: marker,
					Body: marker, State: IntentPending, CreatedAt: t0})
				return err
			},
			func() error {
				return tx.AppendAgentEvent(&AgentEvent{ItemSeq: 1, ClientID: "cli_1", Reason: "answered", At: t0})
			},
			func() error { return tx.UpsertFeishuChat(&FeishuChat{ChatID: "oc", Label: marker}) },
			func() error {
				return tx.InsertArtifact(&Artifact{ID: "art_1", ItemSeq: 2, Round: 1, ClaimGen: 1, UploaderClientID: "cli_1", Name: "f",
					SHA256: "s", UTI: "u", OpenPolicy: "preview", StoredPath: artifact, State: ArtifactAttached, CreatedAt: t0})
			},
			func() error {
				return tx.InsertUpload(&Upload{ID: "up", ItemSeq: 3, ClaimGen: 1, ClientID: "cli_1", Name: "u", Size: 1, SHA256: "s",
					PartPath: part, CreatedAt: t0})
			},
		} {
			if err := f(); err != nil {
				return err
			}
		}
		return nil
	})
	// 生成一份备份（迁移前备份目录里的文件），清除后应被删除。
	if _, err := backupConsistentForTest(st, opts.BackupDir); err != nil {
		t.Fatal(err)
	}
	var instance string
	mustRead(t, st, func(tx ReadTx) error { instance, _, _ = tx.Meta(MetaInstanceID); return nil })

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if code := runChildProcess(t, dir, "clear-and-exit", "", SchemaVersion); code != 45 {
		t.Fatalf("clear child exit %d", code)
	}
	st = openTest(t, opts)
	if err := RemoveBackups(opts.BackupDir); err != nil {
		t.Fatal(err)
	}
	if err := st.Checkpoint(context.Background()); err != nil {
		t.Fatal(err)
	}
	mustRead(t, st, func(tx ReadTx) error {
		if items, _ := tx.ListItems(ItemQuery{}); len(items) != 0 {
			t.Fatalf("items remain %d", len(items))
		}
		for _, tbl := range []string{"timeline", "exchanges", "submissions", "leases", "artifacts", "uploads", "notify_intents",
			"event_log", "undo", "idempotency", "agent_events", "feishu_chats"} {
			var n int
			if err := tx.(*readTx).q.QueryRowContext(context.Background(), "SELECT count(*) FROM "+tbl).Scan(&n); err != nil || n != 0 {
				t.Fatalf("%s: %d rows (%v)", tbl, n, err)
			}
		}
		if cl, _ := tx.ListClients(ClientQuery{}); len(cl) != 1 {
			t.Fatal("clients cleared")
		}
		if s, _ := tx.ListSources(); len(s) != 1 {
			t.Fatal("sources cleared")
		}
		if r, _ := tx.Routes(); len(r) != 1 {
			t.Fatal("routes cleared")
		}
		if s, _ := tx.Settings(); s["privacy.retention"] != "30d" {
			t.Fatal("settings cleared")
		}
		if _, err := tx.Outbound("req"); err != nil {
			t.Fatal("outbound cleared")
		}
		if id, _, _ := tx.Meta(MetaInstanceID); id != instance {
			t.Fatal("instance id changed")
		}
		if f, _ := tx.PendingFileDeletions(); !sameSet(f, []string{artifact, part}) {
			t.Fatalf("pending files = %v", f)
		}
		return nil
	})
	var files []string
	mustRead(t, st, func(tx ReadTx) error { var err error; files, err = tx.PendingFileDeletions(); return err })
	for _, path := range files {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, st, func(tx WriteTx) error { return tx.ClearFileDeletion(path) })
	}
	if err := st.Checkpoint(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seq := insertItem(t, st, "after clear"); seq != 31 {
		t.Fatalf("seq reset: %d", seq)
	}
	if names, _ := ListBackups(opts.BackupDir); len(names) != 0 {
		t.Fatalf("backups remain %v", names)
	}
	// secure_delete + VACUUM + TRUNCATE：数据目录里任何文件都检索不到旧标题。
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte(marker)) {
			t.Errorf("marker found in %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func backupConsistentForTest(st *sqlStore, dir string) (string, error) {
	st.sem <- struct{}{}
	defer func() { <-st.sem }()
	return backupConsistent(context.Background(), st.wconn, dir, SchemaVersion, t0)
}

// TestF9_StorageFull：SQLITE_FULL 折算为 ErrFull，事务回滚，之后仍可写入（SPEC §16 F9）。
func TestF9_StorageFull(t *testing.T) {
	st := newStore(t)
	insertItem(t, st, "before")
	ctx := context.Background()
	var pages int
	if err := st.wconn.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := st.wconn.ExecContext(ctx, "PRAGMA max_page_count = "+strconv.Itoa(pages)); err != nil {
		t.Fatal(err)
	}
	_, err := st.Write(ctx, func(tx WriteTx) error {
		for i := 0; i < 200; i++ {
			it := sampleItem(strings.Repeat("大", 120))
			it.Summary = strings.Repeat("满", 500)
			if err := tx.InsertItem(it); err != nil {
				return err
			}
		}
		return nil
	})
	if !errors.Is(err, ErrFull) {
		t.Fatalf("err = %v, want ErrFull", err)
	}
	if _, err := st.wconn.ExecContext(ctx, "PRAGMA max_page_count = 1073741823"); err != nil {
		t.Fatal(err)
	}
	mustRead(t, st, func(tx ReadTx) error {
		if items, _ := tx.ListItems(ItemQuery{}); len(items) != 1 || tx.Cursor() != 1 {
			t.Fatalf("after full: %d items cursor %d", len(items), tx.Cursor())
		}
		return nil
	})
	if c := mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(sampleItem("after")) }); c.Cursor != 2 {
		t.Fatalf("cursor = %d", c.Cursor)
	}
}

// TestF9_StorageFullInsideSavepoint：savepoint 内磁盘满会让 SQLite 回滚整个事务；
// 之后的写入不得以自动提交方式落盘，Write 返回 ErrFull，cursor 不变（SPEC §16 F9、§6.7）。
func TestF9_StorageFullInsideSavepoint(t *testing.T) {
	st := newStore(t)
	insertItem(t, st, "before")
	ctx := context.Background()
	var pages int
	if err := st.wconn.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	called := false
	st.SetAfterCommit(func(Commit) { called = true })
	if _, err := st.wconn.ExecContext(ctx, "PRAGMA max_page_count = "+strconv.Itoa(pages)); err != nil {
		t.Fatal(err)
	}
	var spErr, laterErr error
	_, err := st.Write(ctx, func(tx WriteTx) error {
		if err := tx.InsertItem(sampleItem("A")); err != nil {
			return err
		}
		spErr = tx.Savepoint(func(tx WriteTx) error {
			for i := 0; i < 200; i++ {
				it := sampleItem(strings.Repeat("大", 120))
				it.Summary = strings.Repeat("满", 500)
				if err := tx.InsertItem(it); err != nil {
					return err
				}
			}
			return nil
		})
		// 调用方把 savepoint 的错误当作业务错误吞掉，继续写。
		laterErr = tx.AppendEventLog(t0, "after savepoint")
		return nil
	})
	if _, err2 := st.wconn.ExecContext(ctx, "PRAGMA max_page_count = 1073741823"); err2 != nil {
		t.Fatal(err2)
	}
	if !errors.Is(spErr, ErrFull) || !errors.Is(laterErr, ErrFull) || !errors.Is(err, ErrFull) {
		t.Fatalf("savepoint=%v later=%v write=%v; want ErrFull", spErr, laterErr, err)
	}
	if called {
		t.Fatal("AfterCommit called")
	}
	mustRead(t, st, func(tx ReadTx) error {
		items, _ := tx.ListItems(ItemQuery{})
		log, _ := tx.EventLog(0)
		if len(items) != 1 || len(log) != 0 || tx.Cursor() != 1 {
			t.Fatalf("partial commit: %d items, %d log, cursor %d", len(items), len(log), tx.Cursor())
		}
		return nil
	})
	if c := mustWrite(t, st, func(tx WriteTx) error { return tx.InsertItem(sampleItem("after")) }); c.Cursor != 2 {
		t.Fatalf("cursor = %d", c.Cursor)
	}
}
