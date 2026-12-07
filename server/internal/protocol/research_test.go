package protocol

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// TestAM041MethodContracts 固定方法角色、变更与幂等属性；不代表 handler 已实现。
func TestAM041MethodContracts(t *testing.T) {
	for _, tc := range []struct {
		name                 Method
		role                 Role
		mutation, idempotent bool
	}{
		{MethodResearchList, RoleUI, false, false},
		{MethodResearchLaunch, RoleUI, true, true},
		{MethodResearchIgnore, RoleUI, true, true},
		{MethodFoloPause, RoleUI, true, true},
	} {
		mi := LookupMethod(tc.name)
		if mi == nil || mi.Roles != tc.role || mi.Mutation != tc.mutation || mi.Idempotent != tc.idempotent {
			t.Fatalf("%s: unexpected method contract: %+v", tc.name, mi)
		}
	}
	if _, ok := LookupMethod(MethodSubscribe).NewParams().(*EmptyParams); ok {
		t.Fatal("subscribe must use SubscribeParams, not EmptyParams")
	}
	if _, ok := LookupMethod(MethodSubscribe).NewParams().(*SubscribeParams); !ok {
		t.Fatal("subscribe params type drift")
	}
}

// TestAM041CapabilityIntersection 覆盖三处声明缺任一项都不产生 research 能力。
func TestAM041CapabilityIntersection(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		client, server, subscribe []string
		want                      bool
	}{
		{name: "all declared", client: []string{"research"}, server: []string{"research"}, subscribe: []string{"research"}, want: true},
		{name: "client missing", client: nil, server: []string{"research"}, subscribe: []string{"research"}},
		{name: "server missing", client: []string{"research"}, server: nil, subscribe: []string{"research"}},
		{name: "subscribe missing", client: []string{"research"}, server: []string{"research"}, subscribe: nil},
		{name: "server lacks research", client: []string{"research"}, server: []string{}, subscribe: []string{"research"}},
		{name: "subscribe excludes research", client: []string{"research"}, server: []string{"research"}, subscribe: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			effective := IntersectFeatures(IntersectFeatures(tc.client, tc.server), tc.subscribe)
			if got := slicesContains(effective, FeatureResearch); got != tc.want {
				t.Fatalf("effective=%v, want research=%v", effective, tc.want)
			}
		})
	}
	if got := IntersectFeatures([]string{"research", "research"}, []string{"research"}); !reflect.DeepEqual(got, []string{"research"}) {
		t.Fatalf("dedup/order: %v", got)
	}
}

func slicesContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// TestAM041ResearchWireShapes 覆盖旧请求、新声明、两种 list 形态与缺省布尔语义。
func TestAM041ResearchWireShapes(t *testing.T) {
	var old HelloParams
	if err := DecodeWire([]byte(`{"client":{"kind":"app","version":"1"}}`), &old); err != nil || old.Client.Features != nil {
		t.Fatalf("old hello decode: %+v, %v", old, err)
	}
	if b, err := json.Marshal(old); err != nil || strings.Contains(string(b), "features") {
		t.Fatalf("old hello must not add features: %s, %v", b, err)
	}
	var declared HelloParams
	if err := DecodeWire([]byte(`{"client":{"kind":"app","version":"1","features":["research"]}}`), &declared); err != nil {
		t.Fatal(err)
	}
	var server HelloResult
	if err := DecodeWire([]byte(`{"server_version":"1","protocol":{"min":1,"max":1},"service":{"accepting":true,"mode":"normal"},"instance_id":null,"features":["research"]}`), &server); err != nil {
		t.Fatal(err)
	}
	var emptySubscribe SubscribeParams
	if err := DecodeWire([]byte(`{}`), &emptySubscribe); err != nil || emptySubscribe.Features != nil {
		t.Fatalf("empty subscribe: %+v, %v", emptySubscribe, err)
	}
	var researchSubscribe SubscribeParams
	if err := DecodeWire([]byte(`{"features":["research"]}`), &researchSubscribe); err != nil {
		t.Fatal(err)
	}

	var summary ResearchListResult
	if err := DecodeWire([]byte(`{"candidates":[],"total_count":0,"truncated":false}`), &summary); err != nil || summary.Candidates == nil || summary.Candidate != nil {
		t.Fatalf("summary shape: %+v, %v", summary, err)
	}
	if b, err := json.Marshal(summary); err != nil || !strings.Contains(string(b), `"candidates":[]`) {
		t.Fatalf("empty candidates must remain an array: %s, %v", b, err)
	}
	var detail ResearchListResult
	if err := DecodeWire([]byte(`{"candidate":{"id":"rc_1","title":"t","version":1,"favorite_count":1,"duplicate_count":0,"first_seen_at":"2026-12-06T01:30:00.000Z","last_added_at":"2026-12-06T01:30:00.000Z","favorites":[],"sources_omitted":1},"total_count":1,"truncated":false}`), &detail); err != nil || detail.Candidate == nil || detail.Candidates != nil {
		t.Fatalf("detail shape: %+v, %v", detail, err)
	}
	var missingCount ResearchListResult
	err := DecodeWire([]byte(`{"candidates":[]}`), &missingCount)
	var protocolErr *Error
	if !errors.As(err, &protocolErr) || protocolErr.Details[DetailField] != "total_count" {
		t.Fatalf("total_count must be required: %v", err)
	}
	var launch ResearchLaunchParams
	if err := DecodeWire([]byte(`{"candidate_id":"rc_1","question":"q","decision":"d","assign_to":{"kind":"agent","client_id":"cli_1"},"skill":"deep-research-memo","external_sources":false}`), &launch); err == nil {
		t.Fatal("expected_version must be required")
	}
	var confirmed ResearchLaunchParams
	raw := `{"request_id":"r","candidate_id":"rc_1","expected_version":1,"question":"q","decision":"d","assign_to":{"kind":"agent","client_id":"cli_1"},"skill":"deep-research-memo","external_sources":false,"acknowledge_source_limit":true}`
	if err := DecodeWire([]byte(raw), &confirmed); err != nil {
		t.Fatal(err)
	}
	if confirmed.ExternalSources == nil || *confirmed.ExternalSources || confirmed.AcknowledgeSourceLimit == nil || !*confirmed.AcknowledgeSourceLimit {
		t.Fatalf("boolean presence lost: %+v", confirmed)
	}
}

// TestAM041EventAndErrorInventories 防止把候选摘要重新做成第五个快照事件或新增错误码。
func TestAM041EventAndErrorInventories(t *testing.T) {
	if _, ok := EventData[EventResearchChanged]; !ok {
		t.Fatal("research.changed missing")
	}
	if _, ok := EventData[EventName("snapshot.research")]; ok {
		t.Fatal("snapshot.research must not exist")
	}
	snapshots := 0
	for name := range EventData {
		if strings.HasPrefix(string(name), "snapshot.") {
			snapshots++
		}
	}
	if snapshots != 4 {
		t.Fatalf("snapshot events = %d, want 4", snapshots)
	}
	wantReasons := []string{
		ArtifactReasonMemoMissing, ArtifactReasonMemoMultiple, ArtifactReasonCitationsMissing,
		ArtifactReasonCitationsUnreadable, ArtifactReasonCitationsTooLarge, ArtifactReasonCitationsInvalidJSON,
		ArtifactReasonCitationsSchema, ArtifactReasonCitationsItemMismatch, ArtifactReasonCitationsRoundMismatch,
		ArtifactReasonCitationsBadEntry, ArtifactReasonCitationsKeyDuplicate, ArtifactReasonCitationsUnknownFKey,
		ArtifactReasonCitationsExternalForbidden,
	}
	seen := map[string]bool{}
	for _, reason := range wantReasons {
		if reason == "" || seen[reason] {
			t.Fatalf("bad reason inventory: %q", reason)
		}
		seen[reason] = true
	}
	if len(seen) != 13 || ResearchReasonSourceLimit == "" || ResearchReasonUnverifiedLineMissing == "" {
		t.Fatal("research reason contract drift")
	}
}

// TestAM041TimelineResearchKeys 固定新增时间线键的类型，不做业务等式断言。
func TestAM041TimelineResearchKeys(t *testing.T) {
	valid := `{"candidate_id":"rc_1","favorites":3,"duplicates":1,"sources_used":2,"sources_omitted":1,"artifacts":[{"id":"art_1","sha256":"abc"}]}`
	var data TimelineData
	if err := json.Unmarshal([]byte(valid), &data); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`{"candidate_id":1}`, `{"favorites":-1}`, `{"duplicates":1.5}`, `{"sources_used":"2"}`,
		`{"sources_omitted":"1"}`, `{"artifacts":{}}`, `{"artifacts":[{"id":1,"sha256":"abc"}]}`,
		`{"artifacts":[{"id":"art_1"}]}`, `{"artifacts":[null]}`,
	} {
		var data TimelineData
		if err := json.Unmarshal([]byte(invalid), &data); err == nil {
			t.Errorf("expected timeline error for %s", invalid)
		}
	}
}
