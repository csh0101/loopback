// recordingTx 对 store.WriteTx 每个写方法的转发：调用前先记一笔“有写入”（见 rectx.go）。
// store.WriteTx 增加写方法时须在这里补上，rectx_test.go 用反射检查没有遗漏。

package timers

import (
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func (r *recordingTx) SetMeta(key string, value string) error {
	r.mark()
	return r.WriteTx.SetMeta(key, value)
}

func (r *recordingTx) NextItemSeq() (int64, error) {
	r.mark()
	return r.WriteTx.NextItemSeq()
}

func (r *recordingTx) InsertItem(it *store.Item) error {
	r.mark()
	return r.WriteTx.InsertItem(it)
}

func (r *recordingTx) UpdateItem(it *store.Item) error {
	r.mark()
	return r.WriteTx.UpdateItem(it)
}

func (r *recordingTx) DeleteItem(seq int64) error {
	r.mark()
	return r.WriteTx.DeleteItem(seq)
}

func (r *recordingTx) AppendTimeline(ev *store.TimelineEvent) error {
	r.mark()
	return r.WriteTx.AppendTimeline(ev)
}

func (r *recordingTx) DeleteTimelineByCursor(itemSeq int64, cursor int64) error {
	r.mark()
	return r.WriteTx.DeleteTimelineByCursor(itemSeq, cursor)
}

func (r *recordingTx) InsertExchange(ex *store.Exchange) error {
	r.mark()
	return r.WriteTx.InsertExchange(ex)
}

func (r *recordingTx) UpdateExchange(ex *store.Exchange) error {
	r.mark()
	return r.WriteTx.UpdateExchange(ex)
}

func (r *recordingTx) InsertSubmission(s *store.Submission) error {
	r.mark()
	return r.WriteTx.InsertSubmission(s)
}

func (r *recordingTx) InsertLease(l *store.Lease) error {
	r.mark()
	return r.WriteTx.InsertLease(l)
}

func (r *recordingTx) UpdateLease(l *store.Lease) error {
	r.mark()
	return r.WriteTx.UpdateLease(l)
}

func (r *recordingTx) InsertArtifact(a *store.Artifact) error {
	r.mark()
	return r.WriteTx.InsertArtifact(a)
}

func (r *recordingTx) UpdateArtifact(a *store.Artifact) error {
	r.mark()
	return r.WriteTx.UpdateArtifact(a)
}

func (r *recordingTx) DeleteArtifact(id string) error {
	r.mark()
	return r.WriteTx.DeleteArtifact(id)
}

func (r *recordingTx) InsertUpload(u *store.Upload) error {
	r.mark()
	return r.WriteTx.InsertUpload(u)
}

func (r *recordingTx) UpdateUpload(u *store.Upload) error {
	r.mark()
	return r.WriteTx.UpdateUpload(u)
}

func (r *recordingTx) DeleteUpload(id string) error {
	r.mark()
	return r.WriteTx.DeleteUpload(id)
}

func (r *recordingTx) InsertClient(c *store.Client) error {
	r.mark()
	return r.WriteTx.InsertClient(c)
}

func (r *recordingTx) UpdateClient(c *store.Client) error {
	r.mark()
	return r.WriteTx.UpdateClient(c)
}

func (r *recordingTx) UpsertSource(s *store.Source) error {
	r.mark()
	return r.WriteTx.UpsertSource(s)
}

func (r *recordingTx) AddRoute(rt protocol.Route) error {
	r.mark()
	return r.WriteTx.AddRoute(rt)
}

func (r *recordingTx) RemoveRoute(rt protocol.Route) error {
	r.mark()
	return r.WriteTx.RemoveRoute(rt)
}

func (r *recordingTx) RemoveRoutesOf(sourceID string, clientID string) error {
	r.mark()
	return r.WriteTx.RemoveRoutesOf(sourceID, clientID)
}

func (r *recordingTx) PutSettings(s protocol.Settings) error {
	r.mark()
	return r.WriteTx.PutSettings(s)
}

func (r *recordingTx) InsertOutbound(o *store.Outbound) error {
	r.mark()
	return r.WriteTx.InsertOutbound(o)
}

func (r *recordingTx) UpdateOutbound(o *store.Outbound) error {
	r.mark()
	return r.WriteTx.UpdateOutbound(o)
}

func (r *recordingTx) InsertUndo(u *store.UndoRecord) error {
	r.mark()
	return r.WriteTx.InsertUndo(u)
}

func (r *recordingTx) DeleteUndo(token string) error {
	r.mark()
	return r.WriteTx.DeleteUndo(token)
}

func (r *recordingTx) PutIdempotency(rt *store.IdempotencyRecord) error {
	r.mark()
	return r.WriteTx.PutIdempotency(rt)
}

func (r *recordingTx) InsertNotifyIntent(n *store.NotifyIntent) (inserted bool, err error) {
	inserted, err = r.WriteTx.InsertNotifyIntent(n)
	if inserted {
		r.mark()
	}
	return inserted, err
}

func (r *recordingTx) UpdateNotifyIntent(n *store.NotifyIntent) error {
	r.mark()
	return r.WriteTx.UpdateNotifyIntent(n)
}

func (r *recordingTx) AppendAgentEvent(e *store.AgentEvent) error {
	r.mark()
	return r.WriteTx.AppendAgentEvent(e)
}

func (r *recordingTx) UpsertFeishuChat(c *store.FeishuChat) error {
	r.mark()
	return r.WriteTx.UpsertFeishuChat(c)
}

func (r *recordingTx) AppendEventLog(at time.Time, text string) error {
	r.mark()
	return r.WriteTx.AppendEventLog(at, text)
}

func (r *recordingTx) QueueFileDeletion(path string) error {
	r.mark()
	return r.WriteTx.QueueFileDeletion(path)
}

func (r *recordingTx) ClearFileDeletion(path string) error {
	r.mark()
	return r.WriteTx.ClearFileDeletion(path)
}

func (r *recordingTx) ClearAll() error {
	r.mark()
	return r.WriteTx.ClearAll()
}
