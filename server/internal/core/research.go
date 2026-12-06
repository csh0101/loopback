package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/oklog/ulid/v2"
	"golang.org/x/text/unicode/norm"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

const (
	researchCandidateViewMax = 200
	researchSimilarity       = 0.5
	researchMarkdownUTI      = "net.daringfireball.markdown"
	researchCitationsName    = "citations.json"
	researchCitationsMax     = 1 << 20
)

var researchCandidateIDPattern = regexp.MustCompile(`^rc_[0-9A-HJKMNP-TV-Z]{26}$`)

// IsResearchItem 报告事项是否带研究简报（AM-041）。
func IsResearchItem(item *store.Item) bool {
	return item != nil && len(item.ResearchJSON) > 0 && !bytes.Equal(bytes.TrimSpace(item.ResearchJSON), []byte("null"))
}

// ResearchBriefOf 解码并校验事项简报；非研究事项返回 ok=false。
func ResearchBriefOf(item *store.Item) (brief protocol.ResearchBriefView, ok bool, err error) {
	if !IsResearchItem(item) {
		return brief, false, nil
	}
	if err := json.Unmarshal(item.ResearchJSON, &brief); err != nil {
		return brief, false, fmt.Errorf("research brief: %w", err)
	}
	if brief.SchemaVersion != protocol.ResearchSchemaVersion || brief.CandidateID == "" {
		return brief, false, fmt.Errorf("research brief: invalid schema or candidate")
	}
	return brief, true, nil
}

func researchSummary(c *store.ResearchCandidate) protocol.ResearchCandidateSummary {
	return protocol.ResearchCandidateSummary{ID: c.ID, Title: c.Title, Version: c.Version,
		DuplicateCount: c.DuplicateCount, FirstSeenAt: protocol.NewTime(c.FirstSeenAt), LastAddedAt: protocol.NewTime(c.LastAddedAt)}
}

func researchSourceView(f *store.ResearchFavorite) protocol.ResearchSourceView {
	view := protocol.ResearchSourceView{Key: "F" + strconv.Itoa(f.Ord), Title: f.Title, URL: f.URL,
		AuthorLabel: f.AuthorLabel, FavoritedAt: protocol.NewTime(f.FavoritedAt)}
	if f.PublishedAt != nil {
		view.PublishedAt = protocol.TimePtr(*f.PublishedAt)
	}
	return view
}

func researchCandidateDetail(ctx context.Context, tx store.ReadTx, c *store.ResearchCandidate, limit int) (*protocol.ResearchCandidateDetail, error) {
	rt, ok := tx.(store.ResearchReader)
	if !ok {
		return nil, protocol.NewError(protocol.CodeInternal, "research store unavailable")
	}
	favorites, err := rt.ListResearchFavorites(c.Seq)
	if err != nil {
		return nil, err
	}
	max := limit
	d := &protocol.ResearchCandidateDetail{ResearchCandidateSummary: researchSummary(c), Favorites: protocol.List[protocol.ResearchSourceView]{}}
	d.FavoriteCount = len(favorites)
	for _, f := range favorites {
		if len(d.Favorites) >= max {
			break
		}
		d.Favorites = append(d.Favorites, researchSourceView(f))
	}
	d.SourcesOmitted = len(favorites) - len(d.Favorites)
	if d.SourcesOmitted < 0 {
		d.SourcesOmitted = 0
	}
	return d, nil
}

func researchCandidateStateError(c *store.ResearchCandidate) *protocol.Error {
	e := protocol.NewError(protocol.CodeInvalidState, "").WithDetail(protocol.DetailState, string(c.State))
	if c.State == store.ResearchCandidateLaunched && c.ItemSeq != nil {
		e = e.WithDetail(protocol.DetailItemID, protocol.FormatItemID(*c.ItemSeq))
	}
	return e
}

// researchService 实现候选查询、同步和暂停（SPEC §5、§8、§9.4）。
type researchService struct {
	c *Core

	syncMu sync.Mutex
	runMu  sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	wake   chan struct{}
}

func newResearchService(c *Core) Research {
	return &researchService{c: c, wake: make(chan struct{}, 1)}
}

func (s *researchService) List(ctx context.Context, tx store.ReadTx, p Principal, in *protocol.ResearchListParams) (*protocol.ResearchListResult, error) {
	if !p.HasFeature(protocol.FeatureResearch) {
		return nil, protocol.NewError(protocol.CodeMethodNotFound, "")
	}
	rt, ok := tx.(store.ResearchReader)
	if !ok {
		return nil, protocol.NewError(protocol.CodeInternal, "research store unavailable")
	}
	if in.CandidateID != "" {
		c, err := rt.ResearchCandidate(in.CandidateID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, protocol.NewError(protocol.CodeNotFound, "")
		}
		if err != nil {
			return nil, err
		}
		if c.State != store.ResearchCandidateNew {
			return nil, researchCandidateStateError(c)
		}
		detail, err := researchCandidateDetail(ctx, tx, c, s.c.Config.ResearchMaxSourcesPerTask)
		if err != nil {
			return nil, err
		}
		total, err := rt.CountResearchCandidates(store.ResearchCandidateNew)
		if err != nil {
			return nil, err
		}
		return &protocol.ResearchListResult{Candidate: detail, TotalCount: total}, nil
	}
	total, err := rt.CountResearchCandidates(store.ResearchCandidateNew)
	if err != nil {
		return nil, err
	}
	candidates, err := rt.ListResearchCandidates(store.ResearchCandidateQuery{States: []store.ResearchCandidateState{store.ResearchCandidateNew},
		Limit: researchCandidateViewMax + 1})
	if err != nil {
		return nil, err
	}
	truncated := len(candidates) > researchCandidateViewMax
	if truncated {
		candidates = candidates[:researchCandidateViewMax]
	}
	out := &protocol.ResearchListResult{TotalCount: total, Truncated: truncated}
	list := make(protocol.List[protocol.ResearchCandidateSummary], 0, len(candidates))
	for _, c := range candidates {
		detail, err := researchCandidateDetail(ctx, tx, c, s.c.Config.ResearchMaxSourcesPerTask)
		if err != nil {
			return nil, err
		}
		detail.Favorites = nil
		detail.SourcesOmitted = 0
		list = append(list, detail.ResearchCandidateSummary)
	}
	out.Candidates = &list
	return out, nil
}

func (s *researchService) Snapshot(ctx context.Context, tx store.ReadTx) (*protocol.ResearchCandidatesSnapshot, error) {
	rt, ok := tx.(store.ResearchReader)
	if !ok {
		return nil, protocol.NewError(protocol.CodeInternal, "research store unavailable")
	}
	total, err := rt.CountResearchCandidates(store.ResearchCandidateNew)
	if err != nil {
		return nil, err
	}
	candidates, err := rt.ListResearchCandidates(store.ResearchCandidateQuery{States: []store.ResearchCandidateState{store.ResearchCandidateNew},
		Limit: researchCandidateViewMax + 1})
	if err != nil {
		return nil, err
	}
	truncated := len(candidates) > researchCandidateViewMax
	if truncated {
		candidates = candidates[:researchCandidateViewMax]
	}
	list := make(protocol.List[protocol.ResearchCandidateSummary], 0, len(candidates))
	for _, c := range candidates {
		detail, err := researchCandidateDetail(ctx, tx, c, s.c.Config.ResearchMaxSourcesPerTask)
		if err != nil {
			return nil, err
		}
		detail.Favorites = nil
		detail.SourcesOmitted = 0
		list = append(list, detail.ResearchCandidateSummary)
	}
	return &protocol.ResearchCandidatesSnapshot{Candidates: list, TotalCount: total, Truncated: truncated}, nil
}

func (s *researchService) Pause(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.FoloPauseParams) error {
	if p.Role != protocol.RoleUI || !p.HasFeature(protocol.FeatureResearch) {
		return protocol.NewError(protocol.CodeMethodNotFound, "")
	}
	if in == nil || in.Paused == nil {
		return protocol.BadRequest("paused", "缺少 paused")
	}
	status := protocol.SourceOK
	if *in.Paused {
		status = protocol.SourcePaused
	}
	if err := s.c.Sources.SetStatus(ctx, tx, protocol.SourceIDFolo, status, ""); err != nil {
		return err
	}
	if !*in.Paused {
		s.Wake()
	}
	return nil
}

// Wake 非阻塞地请求一次同步检查；暂停和未配置时 Sync 仍会直接返回。
func (s *researchService) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *researchService) Sync(ctx context.Context) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.c.ResearchSource == nil {
		return nil
	}
	var src *store.Source
	if err := s.c.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		src, err = tx.Source(protocol.SourceIDFolo)
		return err
	}); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	if src.Status == protocol.SourcePaused || src.Status == protocol.SourceUnconfigured {
		return nil
	}
	return s.sync(ctx)
}

func (s *researchService) sync(ctx context.Context) error {
	if s.c.ResearchSource == nil {
		return nil
	}
	var cursor string
	if err := s.c.Store.Read(ctx, func(tx store.ReadTx) error {
		cursor, _, _ = tx.Meta(store.ResearchMetaCursor)
		return nil
	}); err != nil {
		return err
	}
	now := s.c.Clock.Now()
	added := 0
	for page := 0; page < s.c.Config.FoloMaxSyncPages; page++ {
		fetchCtx, cancel := context.WithTimeout(ctx, time.Duration(s.c.Config.FoloRequestTimeoutSeconds)*time.Second)
		result, err := s.c.ResearchSource.Fetch(fetchCtx, cursor, s.c.Config.FoloSyncPageSize)
		cancel()
		if err != nil {
			return s.syncError(ctx, err)
		}
		commit := false
		_, err = s.c.Write(ctx, func(tx store.WriteTx) error {
			rt, ok := tx.(store.ResearchWriteTx)
			if !ok {
				return protocol.NewError(protocol.CodeInternal, "research store unavailable")
			}
			n, err := ingestResearchFavorites(ctx, s.c, rt, result.Favorites, now)
			if err != nil {
				return err
			}
			added += n
			if err := tx.SetMeta(store.ResearchMetaCursor, result.NextCursor); err != nil {
				return err
			}
			if err := tx.SetMeta(store.ResearchMetaSyncedAt, protocol.NewTime(now).String()); err != nil {
				return err
			}
			commit = true
			return nil
		})
		if err != nil {
			return err
		}
		if commit {
			cursor = result.NextCursor
		}
		if !result.HasMore {
			break
		}
	}
	return s.finishSync(ctx, now, added)
}

func (s *researchService) finishSync(ctx context.Context, now time.Time, added int) error {
	_, err := s.c.Write(ctx, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFolo)
		if err != nil {
			return err
		}
		// 同步期间用户可能已暂停；收尾不能把 paused/unconfigured/removed 改回 ok。
		if src.Status == protocol.SourcePaused || src.Status == protocol.SourceUnconfigured || src.Status == protocol.SourceRemoved {
			return nil
		}
		if err := s.c.Sources.SetStatus(ctx, tx, protocol.SourceIDFolo, protocol.SourceOK, ""); err != nil {
			return err
		}
		src.LastEventAt = &now
		if err := tx.UpsertSource(src); err != nil {
			return err
		}
		if added > 0 {
			if err := tx.(store.ResearchWriteTx).AppendResearchEventLog(now, fmt.Sprintf("Folo 收藏已进入研究候选：%d 条", added)); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

func (s *researchService) syncError(ctx context.Context, err error) error {
	status := protocol.SourceDisconnected
	message := "Folo 同步失败"
	switch {
	case errors.Is(err, protocol.ErrCandidateAuthFailed):
		status, message = protocol.SourceAuthFailed, "Folo 需要重新授权"
	case errors.Is(err, protocol.ErrCandidateSecretUnavailable):
		status, message = protocol.SourceSecretUnavailable, "Folo 凭据不可用"
	case errors.Is(err, protocol.ErrCandidateInvalidResponse):
		status, message = protocol.SourceError, "Folo 返回无效响应"
	}
	_, _ = s.c.Store.Write(ctx, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFolo)
		if err != nil {
			return err
		}
		if src.Status == protocol.SourcePaused || src.Status == protocol.SourceUnconfigured || src.Status == protocol.SourceRemoved {
			return nil
		}
		return s.c.Sources.SetStatus(ctx, tx, protocol.SourceIDFolo, status, message)
	})
	return err
}

func (s *researchService) Start(ctx context.Context) error {
	if s.c.ResearchSource == nil {
		return nil
	}
	s.runMu.Lock()
	if s.cancel != nil {
		s.runMu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.wg.Add(1)
	s.runMu.Unlock()
	go s.run(runCtx)
	return nil
}

func (s *researchService) Stop() error {
	s.runMu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.runMu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	return nil
}

func (s *researchService) run(ctx context.Context) {
	defer s.wg.Done()
	delay := time.Duration(s.c.Config.FoloSyncIntervalSeconds) * time.Second
	backoff := time.Second
	for {
		err := s.Sync(ctx)
		if err != nil {
			slog.WarnContext(ctx, "Folo 同步失败", "code", "fetch_failed")
			delay = backoff
			if backoff < 5*time.Minute {
				backoff *= 2
			}
			if errors.Is(err, protocol.ErrCandidateAuthFailed) || errors.Is(err, protocol.ErrCandidateSecretUnavailable) {
				delay = 10 * time.Minute
			}
		} else {
			delay = time.Duration(s.c.Config.FoloSyncIntervalSeconds) * time.Second
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-time.After(delay):
		}
	}
}

func ingestResearchFavorites(ctx context.Context, c *Core, tx store.ResearchWriteTx, favorites []protocol.RawFavorite, now time.Time) (int, error) {
	added := 0
	for _, raw := range favorites {
		if raw.FoloRef == "" {
			continue
		}
		if _, err := tx.ResearchFavoriteByFoloRef(raw.FoloRef); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return 0, err
		}
		favorite := normalizeResearchFavorite(raw, now)
		if existing, err := tx.ResearchFavoriteByDedupKey(favorite.DedupKey); err == nil {
			candidate, err := tx.ResearchCandidateBySeq(existing.CandidateSeq)
			if err != nil {
				return 0, err
			}
			if candidate.State == store.ResearchCandidateNew {
				candidate.DuplicateCount++
				candidate.Version++
				if err := tx.UpdateResearchCandidate(candidate); err != nil {
					return 0, err
				}
			}
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return 0, err
		}
		if err := ingestResearchFavorite(ctx, c, tx, favorite, now); err != nil {
			return 0, err
		}
		added++
	}
	return added, nil
}

func normalizeResearchFavorite(raw protocol.RawFavorite, now time.Time) *store.ResearchFavorite {
	title := TruncateRunes(NormalizeText(raw.Title, true), 120)
	if title == "" {
		title = "Folo 收藏"
	}
	author := TruncateRunes(NormalizeText(raw.AuthorLabel, true), 80)
	var authorPtr *string
	if author != "" {
		authorPtr = &author
	}
	normalized, dedup := normalizeResearchURL(raw.URL)
	var urlPtr *string
	if normalized != "" {
		urlPtr = &normalized
		dedup = normalized
	} else {
		dedup = raw.FoloRef
	}
	favorited := now
	if raw.FavoritedAt != nil {
		favorited = *raw.FavoritedAt
	}
	return &store.ResearchFavorite{FoloRef: raw.FoloRef, DedupKey: dedup, URL: urlPtr, Title: title, AuthorLabel: authorPtr,
		PublishedAt: raw.PublishedAt, FavoritedAt: favorited, ReceivedAt: now}
}

func normalizeResearchURL(raw string) (normalized, dedup string) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", ""
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		if strings.Contains(host, ":") {
			host = "[" + host + "]:" + port
		} else {
			host = net.JoinHostPort(host, port)
		}
	}
	u.Host = host
	u.Fragment = ""
	if u.Path == "" {
		u.Path = "/"
	} else if len(u.Path) > 1 && strings.HasSuffix(u.Path, "/") {
		u.Path = strings.TrimRight(u.Path, "/")
	}
	query := u.Query()
	for key := range query {
		if strings.HasPrefix(strings.ToLower(key), "utm_") || slices.Contains([]string{"spm", "fbclid", "gclid", "mc_cid", "mc_eid"}, strings.ToLower(key)) {
			query.Del(key)
		}
	}
	u.RawQuery = query.Encode()
	return u.String(), u.String()
}

func ingestResearchFavorite(_ context.Context, c *Core, tx store.ResearchWriteTx, favorite *store.ResearchFavorite, now time.Time) error {
	candidates, err := tx.ListResearchCandidates(store.ResearchCandidateQuery{States: []store.ResearchCandidateState{store.ResearchCandidateNew}})
	if err != nil {
		return err
	}
	var best *store.ResearchCandidate
	bestScore := 0.0
	for _, candidate := range candidates {
		score := researchTitleSimilarity(candidate.Title, favorite.Title)
		if score >= researchSimilarity && score > bestScore {
			best = candidate
			bestScore = score
		}
	}
	if best != nil {
		favorite.CandidateSeq = best.Seq
		favorite.ID = newResearchFavoriteID(c)
		favorite.Ord = 1 << 30
		if err := tx.InsertResearchFavorite(favorite); err != nil {
			return err
		}
		if err := reorderResearchFavorites(tx, best.Seq); err != nil {
			return err
		}
		best.Version++
		best.LastAddedAt = now
		return tx.UpdateResearchCandidate(best)
	}
	candidate := &store.ResearchCandidate{ID: newResearchCandidateID(c), State: store.ResearchCandidateNew, Title: favorite.Title,
		Version: 1, FirstSeenAt: now, LastAddedAt: now}
	if err := tx.InsertResearchCandidate(candidate); err != nil {
		return err
	}
	favorite.CandidateSeq = candidate.Seq
	favorite.ID = newResearchFavoriteID(c)
	favorite.Ord = 1
	return tx.InsertResearchFavorite(favorite)
}

func reorderResearchFavorites(tx store.ResearchWriteTx, candidateSeq int64) error {
	favorites, err := tx.ListResearchFavorites(candidateSeq)
	if err != nil {
		return err
	}
	sort.SliceStable(favorites, func(i, j int) bool {
		if favorites[i].FavoritedAt.Equal(favorites[j].FavoritedAt) {
			return favorites[i].FoloRef < favorites[j].FoloRef
		}
		return favorites[i].FavoritedAt.Before(favorites[j].FavoritedAt)
	})
	for i, favorite := range favorites {
		favorite.Ord = i + 1
		if err := tx.UpdateResearchFavorite(favorite); err != nil {
			return err
		}
	}
	return nil
}

func newResearchCandidateID(c *Core) string {
	return "rc_" + ulid.MustNew(ulid.Timestamp(c.Clock.Now()), c.Rand).String()
}

func newResearchFavoriteID(c *Core) string {
	return "fav_" + ulid.MustNew(ulid.Timestamp(c.Clock.Now()), c.Rand).String()
}

func researchTitleSimilarity(a, b string) float64 {
	left, right := researchTitleTokens(a), researchTitleTokens(b)
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	intersection := 0
	for token := range left {
		if right[token] {
			intersection++
		}
	}
	union := len(left) + len(right) - intersection
	return float64(intersection) / float64(union)
}

func researchTitleTokens(title string) map[string]bool {
	s := strings.ToLower(norm.NFKC.String(title))
	tokens := map[string]bool{}
	var word []rune
	var cjk []rune
	flushWord := func() {
		if len(word) >= 2 {
			tokens[string(word)] = true
		}
		word = nil
	}
	flushCJK := func() {
		if len(cjk) == 1 {
			tokens[string(cjk)] = true
		}
		for i := 0; i+1 < len(cjk); i++ {
			tokens[string(cjk[i:i+2])] = true
		}
		cjk = nil
	}
	for _, r := range s {
		switch {
		case researchIsCJK(r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func researchIsCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

func (t *transitions) LaunchResearch(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ResearchLaunchParams) (*store.Item, error) {
	if p.Role != protocol.RoleUI || !p.HasFeature(protocol.FeatureResearch) {
		return nil, protocol.NewError(protocol.CodeMethodNotFound, "")
	}
	rt, ok := tx.(store.ResearchWriteTx)
	if !ok {
		return nil, protocol.NewError(protocol.CodeInternal, "research store unavailable")
	}
	question, err := checkText("question", in.Question, 1, 120, true)
	if err != nil {
		return nil, err
	}
	decision, err := checkText("decision", in.Decision, 1, 80, false)
	if err != nil {
		return nil, err
	}
	if in.ExpectedVersion == nil || *in.ExpectedVersion < 1 {
		return nil, protocol.BadRequest("expected_version", "缺少 expected_version")
	}
	if !researchCandidateIDPattern.MatchString(in.CandidateID) {
		return nil, protocol.BadRequest("candidate_id", "候选编号不合法")
	}
	if in.Skill != protocol.ResearchSkillDeepMemo {
		return nil, protocol.BadRequest("skill", "skill 不合法")
	}
	if in.AssignTo.Kind != protocol.AssignToAgent || in.AssignTo.ClientID == nil || *in.AssignTo.ClientID == "" {
		return nil, protocol.BadRequest("assign_to", "执行 Agent 不合法")
	}
	candidate, err := rt.ResearchCandidate(in.CandidateID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, protocol.NewError(protocol.CodeNotFound, "")
	}
	if err != nil {
		return nil, err
	}
	favorites, err := rt.ListResearchFavorites(candidate.Seq)
	if err != nil {
		return nil, err
	}
	ack := in.AcknowledgeSourceLimit != nil && *in.AcknowledgeSourceLimit
	check := ResearchLaunchCandidateCheck{Exists: true, State: candidate.State, Version: candidate.Version, ExpectedVersion: *in.ExpectedVersion,
		FavoriteCount: len(favorites), MaxSources: t.c.Config.ResearchMaxSourcesPerTask, AcknowledgeSourceLimit: ack}
	if err := CheckResearchLaunchCandidate(check); err != nil {
		return nil, err
	}
	agent, err := approvedAgent(tx, *in.AssignTo.ClientID)
	if err != nil {
		return nil, err
	}
	if agent == nil {
		return nil, errNotEligible()
	}
	external := in.ExternalSources == nil || *in.ExternalSources
	max := t.c.Config.ResearchMaxSourcesPerTask
	briefSources := make(protocol.List[protocol.ResearchSourceView], 0, min(len(favorites), max))
	for _, favorite := range favorites {
		if len(briefSources) >= max {
			break
		}
		briefSources = append(briefSources, researchSourceView(favorite))
	}
	now := t.c.Clock.Now()
	brief := protocol.ResearchBriefView{SchemaVersion: protocol.ResearchSchemaVersion, Question: question, Decision: decision,
		Skill: in.Skill, ExternalSources: external, CandidateID: candidate.ID, Sources: briefSources,
		SourcesOmitted: len(favorites) - len(briefSources)}
	briefJSON, err := json.Marshal(brief)
	if err != nil {
		return nil, err
	}
	summary := ""
	if storeSummary, err := SettingBool(tx, protocol.SettingPrivacyStoreSummary); err != nil {
		return nil, err
	} else if storeSummary {
		summary = "要做的决策：" + decision
	}
	origin := protocol.Origin{SourceID: protocol.Ptr(protocol.SourceIDFolo), SourceType: protocol.SourceTypeFolo, ChannelLabel: "Folo",
		Ref: &protocol.OriginRef{Key: &candidate.ID}, Trust: protocol.TrustOwner, ContentTrust: protocol.ContentTrustOwner,
		ReceivedAt: protocol.NewTime(now)}
	item := &store.Item{Kind: protocol.KindTask, State: protocol.StatePending, Title: question, Summary: summary, Origin: origin,
		RefKey: candidate.ID, AssigneeClientID: &agent.ID, Round: 1, ResearchJSON: briefJSON,
		CreatedAt: now, UpdatedAt: now, StateEnteredAt: now, GroupEnteredAt: now, Version: 1}
	if err := tx.InsertItem(item); err != nil {
		return nil, err
	}
	candidate.State = store.ResearchCandidateLaunched
	candidate.ItemSeq = &item.Seq
	candidate.Version++
	candidate.LaunchedAt = &now
	if err := rt.UpdateResearchCandidate(candidate); err != nil {
		return nil, err
	}
	createdData := protocol.Object{protocol.TimelineDataReason: "folo_research", protocol.TimelineDataCandidateID: candidate.ID,
		protocol.TimelineDataFavorites: len(favorites), protocol.TimelineDataDuplicates: candidate.DuplicateCount,
		protocol.TimelineDataSourcesUsed: len(briefSources), protocol.TimelineDataSourcesOmitted: brief.SourcesOmitted}
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemCreated,
		fmt.Sprintf("你从 %d 条 Folo 收藏发起了研究", len(favorites)), createdData); err != nil {
		return nil, err
	}
	if err := t.tl(ctx, tx, item, ActorUser, protocol.TLItemAssigned, "交给 "+agent.DisplayName,
		protocol.Object{protocol.TimelineDataBy: agent.ID}); err != nil {
		return nil, err
	}
	if err := rt.AppendResearchEventLog(now, item.ID()+" 已创建（Folo 研究）"); err != nil {
		return nil, err
	}
	return item, nil
}

func (t *transitions) IgnoreResearch(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ResearchIgnoreParams) error {
	if p.Role != protocol.RoleUI || !p.HasFeature(protocol.FeatureResearch) {
		return protocol.NewError(protocol.CodeMethodNotFound, "")
	}
	rt, ok := tx.(store.ResearchWriteTx)
	if !ok {
		return protocol.NewError(protocol.CodeInternal, "research store unavailable")
	}
	if in.ExpectedVersion == nil || *in.ExpectedVersion < 1 {
		return protocol.BadRequest("expected_version", "缺少 expected_version")
	}
	if !researchCandidateIDPattern.MatchString(in.CandidateID) {
		return protocol.BadRequest("candidate_id", "候选编号不合法")
	}
	candidate, err := rt.ResearchCandidate(in.CandidateID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.NewError(protocol.CodeNotFound, "")
	}
	if err != nil {
		return err
	}
	if candidate.State != store.ResearchCandidateNew {
		return researchCandidateStateError(candidate)
	}
	if candidate.Version != *in.ExpectedVersion {
		return protocol.NewError(protocol.CodeVersionConflict, "")
	}
	now := t.c.Clock.Now()
	candidate.State = store.ResearchCandidateIgnored
	candidate.Version++
	candidate.IgnoredAt = &now
	if err := rt.UpdateResearchCandidate(candidate); err != nil {
		return err
	}
	return rt.AppendResearchEventLog(now, "已忽略一组研究候选")
}
