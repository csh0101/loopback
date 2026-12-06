package artifacts

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

const (
	researchMarkdownUTI   = "net.daringfireball.markdown"
	researchCitationsName = "citations.json"
	researchCitationsMax  = 1 << 20
)

var researchCitationKey = regexp.MustCompile(`^[FE][1-9][0-9]*$`)

// ValidateResearch 实现 core.ResearchArtifactValidator（AM-041 / SPEC §7.3）。
// 只检查文件名、UTI、大小和 citations.json 的结构；不读取 Markdown 正文、不验证事实、不抓取 URL。
func (s *Service) Validate(ctx context.Context, tx store.WriteTx, in core.ResearchSubmission) error {
	memos := 0
	var citations *store.Artifact
	for _, artifact := range in.Artifacts {
		if artifact.UTI == researchMarkdownUTI {
			memos++
		}
		if artifact.Name == researchCitationsName {
			if citations != nil {
				return researchArtifactError(protocol.ArtifactReasonCitationsInvalidJSON, artifact.ID)
			}
			citations = artifact
		}
	}
	if memos == 0 {
		return researchArtifactError(protocol.ArtifactReasonMemoMissing, "")
	}
	if memos > 1 {
		return researchArtifactError(protocol.ArtifactReasonMemoMultiple, "")
	}
	if citations == nil {
		return researchArtifactError(protocol.ArtifactReasonCitationsMissing, "")
	}
	if citations.Missing || citations.StoredPath == "" {
		return researchArtifactError(protocol.ArtifactReasonCitationsUnreadable, citations.ID)
	}
	info, err := os.Stat(citations.StoredPath)
	if err != nil || !info.Mode().IsRegular() {
		return researchArtifactError(protocol.ArtifactReasonCitationsUnreadable, citations.ID)
	}
	if info.Size() > researchCitationsMax {
		return researchArtifactError(protocol.ArtifactReasonCitationsTooLarge, citations.ID)
	}
	raw, err := os.ReadFile(citations.StoredPath)
	if err != nil {
		return researchArtifactError(protocol.ArtifactReasonCitationsUnreadable, citations.ID)
	}
	if len(raw) > researchCitationsMax || !utf8.Valid(raw) {
		return researchArtifactError(protocol.ArtifactReasonCitationsTooLarge, citations.ID)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil || document == nil {
		return researchArtifactError(protocol.ArtifactReasonCitationsInvalidJSON, citations.ID)
	}
	format, formatOK := researchJSONString(document["format"])
	version, versionOK := researchJSONInt(document["version"])
	if !formatOK || !versionOK || format != "loopback-citations" || version != 1 {
		return researchArtifactError(protocol.ArtifactReasonCitationsSchema, citations.ID)
	}
	rawCitations, exists := document["citations"]
	if !exists || strings.TrimSpace(string(rawCitations))[0] != '[' {
		return researchArtifactError(protocol.ArtifactReasonCitationsSchema, citations.ID)
	}
	itemID, itemOK := researchJSONString(document["item_id"])
	if !itemOK || itemID != string(in.ItemID) {
		return researchArtifactError(protocol.ArtifactReasonCitationsItemMismatch, citations.ID)
	}
	round, roundOK := researchJSONInt(document["round"])
	if !roundOK || round != in.Round {
		return researchArtifactError(protocol.ArtifactReasonCitationsRoundMismatch, citations.ID)
	}
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(rawCitations, &entries); err != nil {
		return researchArtifactError(protocol.ArtifactReasonCitationsBadEntry, citations.ID)
	}
	briefKeys := map[string]bool{}
	for _, source := range in.Brief.Sources {
		briefKeys[source.Key] = true
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		key, keyOK := researchJSONString(entry["key"])
		kind, kindOK := researchJSONString(entry["kind"])
		status, statusOK := researchJSONString(entry["status"])
		if !keyOK || !keyRE(key) || !kindOK || (kind != "folo" && kind != "external") ||
			!statusOK || (status != "read" && status != "listed" && status != "unreachable") {
			return researchArtifactError(protocol.ArtifactReasonCitationsBadEntry, citations.ID)
		}
		if _, ok := researchJSONString(entry["title"]); !ok {
			return researchArtifactError(protocol.ArtifactReasonCitationsBadEntry, citations.ID)
		}
		rawURL, exists := entry["url"]
		if !exists {
			return researchArtifactError(protocol.ArtifactReasonCitationsBadEntry, citations.ID)
		}
		if string(rawURL) != "null" {
			u, ok := researchJSONString(rawURL)
			if !ok || u == "" || !researchHTTPURL(u) {
				return researchArtifactError(protocol.ArtifactReasonCitationsBadEntry, citations.ID)
			}
		}
		if retrieved, exists := entry["retrieved_at"]; exists && string(retrieved) != "null" {
			value, ok := researchJSONString(retrieved)
			if !ok {
				return researchArtifactError(protocol.ArtifactReasonCitationsBadEntry, citations.ID)
			}
			if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
				return researchArtifactError(protocol.ArtifactReasonCitationsBadEntry, citations.ID)
			}
		}
		if seen[key] {
			return researchArtifactError(protocol.ArtifactReasonCitationsKeyDuplicate, citations.ID)
		}
		seen[key] = true
		if kind == "folo" && !briefKeys[key] {
			return researchArtifactError(protocol.ArtifactReasonCitationsUnknownFKey, citations.ID)
		}
		if kind == "external" && !in.Brief.ExternalSources {
			return researchArtifactError(protocol.ArtifactReasonCitationsExternalForbidden, citations.ID)
		}
	}
	return nil
}

func keyRE(key string) bool { return researchCitationKey.MatchString(key) }

func researchHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

func researchJSONString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func researchJSONInt(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false
	}
	return value, true
}

func researchArtifactError(reason, artifactID string) error {
	e := protocol.NewError(protocol.CodeArtifactInvalid, "").WithDetail(protocol.DetailReason, reason)
	if artifactID != "" {
		e = e.WithDetail(protocol.DetailArtifactID, artifactID)
	}
	return e
}

var _ core.ResearchArtifactValidator = (*Service)(nil)
