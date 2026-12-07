package artifacts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

func TestAM041ResearchArtifactValidatorReasons(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	memo := &store.Artifact{ID: "memo", UTI: researchMarkdownUTI, Name: "memo.md"}
	validCitations := `{"format":"loopback-citations","version":1,"item_id":"task_1","round":1,"citations":[{"key":"F1","kind":"folo","title":"来源","url":null,"retrieved_at":null,"status":"read"}]}`
	brief := protocol.ResearchBriefView{SchemaVersion: 1, CandidateID: "rc_1", ExternalSources: false,
		Sources: protocol.List[protocol.ResearchSourceView]{{Key: "F1", Title: "来源", FavoritedAt: protocol.NewTime(time.Now())}}}
	citationPath := write("citations.json", validCitations)
	citations := &store.Artifact{ID: "citations", UTI: "public.json", Name: researchCitationsName, StoredPath: citationPath}
	service := &Service{}
	base := core.ResearchSubmission{ItemID: "task_1", Round: 1, Brief: brief, Artifacts: []*store.Artifact{memo, citations}}
	if err := service.Validate(context.Background(), nil, base); err != nil {
		t.Fatalf("valid submission: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*core.ResearchSubmission)
		reason string
	}{
		{"memo missing", func(in *core.ResearchSubmission) { in.Artifacts = []*store.Artifact{citations} }, protocol.ArtifactReasonMemoMissing},
		{"memo multiple", func(in *core.ResearchSubmission) { in.Artifacts = []*store.Artifact{memo, memo, citations} }, protocol.ArtifactReasonMemoMultiple},
		{"citations missing", func(in *core.ResearchSubmission) { in.Artifacts = []*store.Artifact{memo} }, protocol.ArtifactReasonCitationsMissing},
		{"citations duplicate", func(in *core.ResearchSubmission) { in.Artifacts = []*store.Artifact{memo, citations, citations} }, protocol.ArtifactReasonCitationsInvalidJSON},
		{"unreadable", func(in *core.ResearchSubmission) {
			bad := *citations
			bad.StoredPath = filepath.Join(dir, "missing.json")
			in.Artifacts = []*store.Artifact{memo, &bad}
		}, protocol.ArtifactReasonCitationsUnreadable},
		{"invalid json", func(in *core.ResearchSubmission) {
			bad := *citations
			bad.StoredPath = write("bad.json", "{")
			in.Artifacts = []*store.Artifact{memo, &bad}
		}, protocol.ArtifactReasonCitationsInvalidJSON},
		{"schema", func(in *core.ResearchSubmission) {
			bad := *citations
			bad.StoredPath = write("schema.json", strings.Replace(validCitations, "loopback-citations", "other", 1))
			in.Artifacts = []*store.Artifact{memo, &bad}
		}, protocol.ArtifactReasonCitationsSchema},
		{"item mismatch", func(in *core.ResearchSubmission) { in.ItemID = "task_2" }, protocol.ArtifactReasonCitationsItemMismatch},
		{"round mismatch", func(in *core.ResearchSubmission) { in.Round = 2 }, protocol.ArtifactReasonCitationsRoundMismatch},
		{"bad entry", func(in *core.ResearchSubmission) {
			bad := *citations
			bad.StoredPath = write("entry.json", strings.Replace(validCitations, `"status":"read"`, `"status":"wrong"`, 1))
			in.Artifacts = []*store.Artifact{memo, &bad}
		}, protocol.ArtifactReasonCitationsBadEntry},
		{"duplicate key", func(in *core.ResearchSubmission) {
			bad := *citations
			bad.StoredPath = write("duplicate.json", strings.Replace(validCitations, `"citations":[`, `"citations":[{"key":"F1","kind":"folo","title":"来源","url":null,"status":"read"},`, 1))
			in.Artifacts = []*store.Artifact{memo, &bad}
		}, protocol.ArtifactReasonCitationsKeyDuplicate},
		{"unknown f key", func(in *core.ResearchSubmission) { in.Brief.Sources = nil }, protocol.ArtifactReasonCitationsUnknownFKey},
		{"external forbidden", func(in *core.ResearchSubmission) {
			bad := *citations
			bad.StoredPath = write("external.json", strings.Replace(validCitations, `"kind":"folo"`, `"kind":"external"`, 1))
			in.Artifacts = []*store.Artifact{memo, &bad}
		}, protocol.ArtifactReasonCitationsExternalForbidden},
		{"too large", func(in *core.ResearchSubmission) {
			bad := *citations
			bad.StoredPath = write("large.json", strings.Repeat("x", researchCitationsMax+1))
			in.Artifacts = []*store.Artifact{memo, &bad}
		}, protocol.ArtifactReasonCitationsTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			in.Artifacts = append([]*store.Artifact(nil), base.Artifacts...)
			tc.mutate(&in)
			err := service.Validate(context.Background(), nil, in)
			var pe *protocol.Error
			if !errors.As(err, &pe) || pe.Code != protocol.CodeArtifactInvalid || pe.Details[protocol.DetailReason] != tc.reason {
				t.Fatalf("error = %v, want reason %s", err, tc.reason)
			}
		})
	}
	_ = json.Marshal
}
