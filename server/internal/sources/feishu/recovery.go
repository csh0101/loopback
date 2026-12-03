package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

const feishuThreadLimit = 1000

func feishuGapKey(chat string) string    { return "feishu.history_gap." + chat }
func feishuThreadKey(chat string) string { return "feishu.threads." + chat }

func feishuReadGap(tx store.ReadTx, chat string) (time.Time, error) {
	value, _, err := tx.Meta(feishuGapKey(chat))
	if err != nil || value == "" {
		return time.Time{}, err
	}
	return time.Parse(protocol.TimeLayout, value)
}

func feishuSaveGap(tx store.WriteTx, chat string, at time.Time) error {
	current, err := feishuReadGap(tx, chat)
	if err != nil {
		return err
	}
	if !current.IsZero() && !at.Before(current) {
		return nil
	}
	return tx.SetMeta(feishuGapKey(chat), protocol.NewTime(at).String())
}

// Persist an earlier checkpoint before enriching any late frame. A newer
// committed message cannot hide this event from recovery if its write fails.
func (a *Adapter) feishuProtectLateEvent(ctx context.Context, m feishuEvent) error {
	if m.Trigger == sources.TriggerReaction || m.ChatType != sources.ChatGroup || m.ChatID == "" || m.At.IsZero() {
		return nil
	}
	late, newThread := false, false
	err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		chat, err := tx.FeishuChat(m.ChatID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		late = chat.WatermarkTime != nil && (m.At.Before(*chat.WatermarkTime) || (m.At.Equal(*chat.WatermarkTime) && m.RefKey < chat.WatermarkMessageID))
		if m.threadID != "" {
			threads, err := feishuReadThreads(tx, m.ChatID)
			if err != nil {
				return err
			}
			newThread = !slices.Contains(threads, m.threadID)
		}
		return nil
	})
	if err != nil || (!late && !newThread) {
		return err
	}
	_, err = a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
		if late {
			if err := feishuSaveGap(tx, m.ChatID, m.At); err != nil {
				return err
			}
		}
		if newThread {
			return feishuRememberThread(tx, m.ChatID, m.threadID)
		}
		return nil
	})
	return err
}

func feishuReadThreads(tx store.ReadTx, chat string) ([]string, error) {
	value, _, err := tx.Meta(feishuThreadKey(chat))
	if err != nil || value == "" {
		return nil, err
	}
	var threads []string
	err = json.Unmarshal([]byte(value), &threads)
	return threads, err
}

func feishuRememberThread(tx store.WriteTx, chat, thread string) error {
	threads, err := feishuReadThreads(tx, chat)
	if err != nil {
		return err
	}
	if len(threads) > 0 && threads[len(threads)-1] == thread {
		return nil
	}
	if i := slices.Index(threads, thread); i >= 0 {
		threads = slices.Delete(threads, i, i+1)
	}
	threads = append(threads, thread)
	if len(threads) > feishuThreadLimit {
		threads = threads[len(threads)-feishuThreadLimit:]
	}
	data, err := json.Marshal(threads)
	if err != nil {
		return err
	}
	return tx.SetMeta(feishuThreadKey(chat), string(data))
}
