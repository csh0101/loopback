package timers

import (
	"github.com/csh0101/loopback/server/internal/store"
)

// recordingTx 包装巡检事务，记录是否发生过任何写入（SPEC §18.7）。
//
// 巡检每个 clock.tick_seconds 运行一次，绝大多数周期什么都不用做。store.Write 每次提交都会推进 event_cursor、
// 触发提交回调并落盘，所以巡检在没有任何写入时回滚事务，而不是提交一个空事务。
// 判断依据是“是否调用过写方法”（含委托给通知策略、成果服务的步骤），而不是变更集是否为空：
// 有些写入（例如 Meta、待删除文件表）不登记变更集，按变更集判断会把它们一起回滚掉。
type recordingTx struct {
	store.WriteTx
	dirty *bool
}

func newRecordingTx(tx store.WriteTx) *recordingTx {
	var d bool
	return &recordingTx{WriteTx: tx, dirty: &d}
}

func (r *recordingTx) mark() { *r.dirty = true }

// wrote 报告事务里是否有写入（写方法调用，或手动登记的变更）。
func (r *recordingTx) wrote() bool { return *r.dirty || !r.WriteTx.Changes().Empty() }

// Savepoint 包装内层事务；fn 失败时写入被回滚，记录也恢复到进入前的值。
func (r *recordingTx) Savepoint(fn func(tx store.WriteTx) error) error {
	before := *r.dirty
	err := r.WriteTx.Savepoint(func(inner store.WriteTx) error {
		return safely(func() error { return fn(&recordingTx{WriteTx: inner, dirty: r.dirty}) })
	})
	if err != nil {
		*r.dirty = before
	}
	return err
}

// Purge 只有真的删掉了数据才算写入（清理类步骤每分钟执行一次，多数时候什么也不删）。
func (r *recordingTx) Purge(spec store.PurgeSpec) (store.PurgeResult, error) {
	res, err := r.WriteTx.Purge(spec)
	if err != nil || res != (store.PurgeResult{}) {
		r.mark()
	}
	return res, err
}
