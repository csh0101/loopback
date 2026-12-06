package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// 金样例目录（SPEC §3.5 testdata/protocol，P-10）。
const goldenDir = "../../testdata/protocol"

// goldenTypes 把 types/<Type>.<case>.json 的 Type 映射到 Go 类型（SPEC §6.4）。
var goldenTypes = map[string]func() any{
	"ClientRef":                  func() any { return new(ClientRef) },
	"OriginRef":                  func() any { return new(OriginRef) },
	"Origin":                     func() any { return new(Origin) },
	"Step":                       func() any { return new(Step) },
	"Exchange":                   func() any { return new(Exchange) },
	"ArtifactMeta":               func() any { return new(ArtifactMeta) },
	"Submission":                 func() any { return new(Submission) },
	"Resume":                     func() any { return new(Resume) },
	"TimelineEvent":              func() any { return new(TimelineEvent) },
	"ItemView":                   func() any { return new(ItemView) },
	"TaskView":                   func() any { return new(TaskView) },
	"ClientView":                 func() any { return new(ClientView) },
	"SourceView":                 func() any { return new(SourceView) },
	"Counts":                     func() any { return new(Counts) },
	"ServiceView":                func() any { return new(ServiceView) },
	"Settings":                   func() any { return new(Settings) },
	"LogLine":                    func() any { return new(LogLine) },
	"Notify":                     func() any { return new(Notify) },
	"Route":                      func() any { return new(Route) },
	"SnoozeView":                 func() any { return new(SnoozeView) },
	"AlertView":                  func() any { return new(AlertView) },
	"TaskOrigin":                 func() any { return new(TaskOrigin) },
	"FeishuView":                 func() any { return new(FeishuView) },
	"ResearchSourceView":         func() any { return new(ResearchSourceView) },
	"ResearchCandidateSummary":   func() any { return new(ResearchCandidateSummary) },
	"ResearchCandidateDetail":    func() any { return new(ResearchCandidateDetail) },
	"ResearchBriefView":          func() any { return new(ResearchBriefView) },
	"ResearchCandidatesSnapshot": func() any { return new(ResearchCandidatesSnapshot) },
	"ResearchChangedData":        func() any { return new(ResearchChangedData) },
}

// decodeStrict 解析 JSON，拒绝未知字段（保证金样例字段名与类型一致）。
func decodeStrict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return fmt.Errorf("trailing data")
	}
	return nil
}

func normalize(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	return v
}

// assertRoundTrip 是 P-10：解析后重新序列化，与原样例等价。
func assertRoundTrip(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := decodeStrict(raw, v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if err := DecodeWire(raw, v); err != nil {
		t.Fatalf("wire decode: %v", err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if a, b := normalize(t, raw), normalize(t, out); !reflect.DeepEqual(a, b) {
		t.Fatalf("round trip mismatch\n want: %s\n  got: %s", compact(raw), out)
	}
}

func compact(b []byte) string {
	var buf bytes.Buffer
	_ = json.Compact(&buf, b)
	return buf.String()
}

func readGolden(t *testing.T, sub string) map[string][]byte {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(goldenDir, sub, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden files in %s: %v", sub, err)
	}
	out := map[string][]byte{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[strings.TrimSuffix(filepath.Base(f), ".json")] = b
	}
	return out
}

func TestGoldenTypes(t *testing.T) {
	seen := map[string]bool{}
	for name, raw := range readGolden(t, "types") {
		typ := strings.SplitN(name, ".", 2)[0]
		mk, ok := goldenTypes[typ]
		if !ok {
			t.Errorf("%s: unknown type %q", name, typ)
			continue
		}
		seen[typ] = true
		t.Run(name, func(t *testing.T) { assertRoundTrip(t, raw, mk()) })
	}
	for typ := range goldenTypes {
		if !seen[typ] {
			t.Errorf("type %s has no golden sample", typ)
		}
	}
}

func TestGoldenEvents(t *testing.T) {
	seen := map[EventName]bool{}
	for name, raw := range readGolden(t, "events") {
		t.Run(name, func(t *testing.T) {
			var ev Event
			if err := decodeStrict(raw, &ev); err != nil {
				t.Fatal(err)
			}
			if string(ev.Event) != name || ev.V != Version {
				t.Fatalf("file %s holds event %q v=%d", name, ev.Event, ev.V)
			}
			mk, ok := EventData[ev.Event]
			if !ok {
				t.Fatalf("unknown event %q", ev.Event)
			}
			seen[ev.Event] = true
			data := mk()
			assertRoundTrip(t, ev.Data, data)
			ev2, err := NewEvent(ev.Event, ev.Seq, data)
			if err != nil {
				t.Fatal(err)
			}
			out, _ := json.Marshal(ev2)
			if !reflect.DeepEqual(normalize(t, raw), normalize(t, out)) {
				t.Fatalf("envelope mismatch: %s", out)
			}
		})
	}
	for name := range EventData {
		if !seen[name] {
			t.Errorf("event %s has no golden sample", name)
		}
	}
}

func TestGoldenMethods(t *testing.T) {
	seen := map[Method]bool{}
	for name, raw := range readGolden(t, "methods") {
		method := Method(strings.SplitN(name, "@", 2)[0]) // <method>.json 或 <method>@<variant>.json
		t.Run(name, func(t *testing.T) {
			mi := LookupMethod(method)
			if mi == nil {
				t.Fatalf("unknown method %q", method)
			}
			seen[method] = true
			var pair struct {
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
			}
			if err := decodeStrict(raw, &pair); err != nil {
				t.Fatal(err)
			}
			assertRoundTrip(t, pair.Params, mi.NewParams())
			assertRoundTrip(t, pair.Result, mi.NewResult())
			if mi.Mutation && !bytes.Contains(pair.Result, []byte(`"cursor"`)) {
				t.Errorf("mutation result without cursor")
			}
		})
	}
	for _, mi := range Methods {
		if !seen[mi.Name] {
			t.Errorf("method %s has no golden sample", mi.Name)
		}
	}
}

func TestGoldenEnvelopes(t *testing.T) {
	for name, raw := range readGolden(t, "envelopes") {
		t.Run(name, func(t *testing.T) {
			switch {
			case strings.HasPrefix(name, "request."):
				var req Request
				if err := decodeStrict(raw, &req); err != nil {
					t.Fatal(err)
				}
				mi := LookupMethod(req.Method)
				if mi == nil || "request."+string(req.Method) != name {
					t.Fatalf("bad method %q", req.Method)
				}
				if req.Params != nil {
					assertRoundTrip(t, req.Params, mi.NewParams())
				}
				assertRoundTrip(t, raw, new(Request))
			case strings.HasPrefix(name, "response.ok."):
				var resp Response
				if err := decodeStrict(raw, &resp); err != nil {
					t.Fatal(err)
				}
				mi := LookupMethod(Method(strings.TrimPrefix(name, "response.ok.")))
				if mi == nil || !resp.OK || resp.Error != nil {
					t.Fatalf("bad ok envelope")
				}
				assertRoundTrip(t, resp.Result, mi.NewResult())
				assertRoundTrip(t, raw, new(Response))
			case strings.HasPrefix(name, "response.error."):
				var resp Response
				if err := decodeStrict(raw, &resp); err != nil {
					t.Fatal(err)
				}
				if resp.OK || resp.Error == nil || resp.Result != nil {
					t.Fatalf("bad error envelope")
				}
				c := resp.Error.Code
				if "response.error."+string(c) != name || !c.Known() || resp.Error.Retryable != c.Retryable() {
					t.Fatalf("bad code %s / retryable %v", c, resp.Error.Retryable)
				}
				assertRoundTrip(t, raw, new(Response))
			default:
				t.Fatalf("unknown envelope file %s", name)
			}
		})
	}
}

func TestGoldenCredentials(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "cli", "credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	assertRoundTrip(t, raw, new(CredentialsFile))
}

func strs[T ~string](v []T) []string {
	out := make([]string, len(v))
	for i, s := range v {
		out[i] = string(s)
	}
	return out
}

func TestGoldenEnums(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "enums.json"))
	if err != nil {
		t.Fatal(err)
	}
	var enums map[string][]string
	if err := json.Unmarshal(raw, &enums); err != nil {
		t.Fatal(err)
	}
	var events []string
	for name := range EventData {
		events = append(events, string(name))
	}
	want := map[string][]string{
		"State":        strs(AllStates),
		"TimelineType": strs(AllTimelineTypes),
		"ErrorCode":    strs(AllErrorCodes),
		"Event":        events,
		"Kind":         {string(KindTask), string(KindSelf), string(KindWait), string(KindAlert)},
		"Group":        {string(GroupNeed), string(GroupPending), string(GroupRunning), string(GroupLater), string(GroupDone), string(GroupHidden)},
		"WaitReason": strs([]WaitReason{WaitClaimable, WaitRework, WaitAnswered, WaitRejected, WaitAccepted, WaitUserReleased,
			WaitDismissed, WaitTakenOver, WaitClientRemoved, WaitRestored, WaitTimeout}),
		"LeaseEndReason": strs([]LeaseEndReason{LeaseSubmitted, LeaseReleased, LeaseUserReleased, LeaseDismissed, LeaseTakenOver,
			LeaseClientRemoved, LeaseReissued, LeaseUnknown}),
		"NotifyCategory": {NotifyReview, NotifyInput, NotifyBlocked, NotifyWaitReply, NotifySnoozeDue, NotifyApproval, NotifyRemind24, NotifySummary},
		"SourceStatus": {SourceOK, SourcePaused, SourceDisconnected, SourceAuthFailed, SourceSecretUnavailable, SourceError,
			SourceUnconfigured, SourceRemoved},
	}
	for typ, values := range wireEnums {
		want[typ.Name()] = values
	}
	if len(want) != len(enums) {
		t.Errorf("enum inventories differ: %d definitions vs %d goldens", len(want), len(enums))
	}
	for k, w := range want {
		got := append([]string(nil), enums[k]...)
		w = append([]string(nil), w...)
		sort.Strings(got)
		sort.Strings(w)
		if !reflect.DeepEqual(got, w) {
			t.Errorf("enum %s: golden %v, go %v", k, got, w)
		}
	}
	for _, s := range AllStates {
		_ = GroupOf(s)
	}
}

func TestGoldenErrors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "errors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		Retryable map[ErrorCode]bool     `json:"retryable"`
		ExitCode  map[ErrorCode]ExitCode `json:"exit_code"`
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Retryable) != len(AllErrorCodes) || len(g.ExitCode) != len(AllErrorCodes) {
		t.Fatalf("errors.json must list all %d codes", len(AllErrorCodes))
	}
	for _, c := range AllErrorCodes {
		if r, ok := g.Retryable[c]; !ok || c.Retryable() != r {
			t.Errorf("%s retryable: go %v golden %v", c, c.Retryable(), g.Retryable[c])
		}
		if exit, ok := g.ExitCode[c]; !ok || ExitCodeFor(c) != exit {
			t.Errorf("%s exit: go %d golden %d", c, ExitCodeFor(c), g.ExitCode[c])
		}
	}
}

func TestItemID(t *testing.T) {
	for _, in := range []string{"task_7", "task_007", "7"} {
		got, err := NormalizeItemID(in)
		if err != nil || got != "task_007" {
			t.Errorf("%s -> %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "task_", "x7", "task_-1", "0", "task_7a"} {
		if _, err := ParseItemID(in); err == nil {
			t.Errorf("%q should fail", in)
		}
	}
	if FormatItemID(1234) != "task_1234" {
		t.Error("format")
	}
}

func TestMethodTable(t *testing.T) {
	if len(Methods) != 64 {
		t.Errorf("SPEC §6.5 plus AM-041 lists 64 methods, table has %d", len(Methods))
	}
	for _, mi := range Methods {
		if mi.Idempotent && !mi.Mutation {
			t.Errorf("%s idempotent but not mutation", mi.Name)
		}
		if mi.Idempotent {
			if _, ok := reflect.TypeOf(mi.NewParams()).Elem().FieldByName("RequestID"); !ok {
				t.Errorf("%s params lack request_id", mi.Name)
			}
		}
		if mi.Mutation {
			if _, ok := reflect.TypeOf(mi.NewResult()).Elem().FieldByName("Cursor"); !ok {
				t.Errorf("%s result lacks cursor", mi.Name)
			}
		}
	}
}

func TestRequiredFieldsDetectable(t *testing.T) {
	var a ItemsAssignParams
	if err := json.Unmarshal([]byte(`{"item_id":"task_1"}`), &a); err != nil || a.ClientID.Present || a.ExpectedVersion != nil {
		t.Fatalf("absent fields must be detectable: %+v %v", a, err)
	}
	if err := json.Unmarshal([]byte(`{"item_id":"task_1","client_id":null,"expected_version":0}`), &a); err != nil ||
		!a.ClientID.Present || a.ClientID.Value != nil || a.ExpectedVersion == nil {
		t.Fatalf("null must be present: %+v %v", a, err)
	}
	var s ServiceSetAcceptingParams
	if err := json.Unmarshal([]byte(`{}`), &s); err != nil || s.Accepting != nil {
		t.Fatalf("accepting absent must be nil")
	}
}

// §6.3 role policy is an independent oracle for the registration table.
func TestPermissionMatrix(t *testing.T) {
	for _, m := range Methods {
		want := RoleUI
		switch name := string(m.Name); {
		case name == "hello" || name == "status" || name == "clients.register":
			want = RoleAll
		case name == "clients.wait_approval":
			want = RolePending | RoleAgent | RoleSource
		case strings.HasPrefix(name, "tasks.") || strings.HasPrefix(name, "artifacts.") || name == "agents.heartbeat":
			want = RoleAgent
		case name == "items.push" || name == "sources.report":
			want = RoleSource
		}
		if m.Roles != want {
			t.Errorf("%s: got roles %d, want %d", m.Name, m.Roles, want)
		}
	}
}

// Negative fixtures are written from §6.4, independently of the Go/Swift model declarations.
func TestInvalidWireTypes(t *testing.T) {
	var examples []struct {
		Type, Base, Remove string
		Set                map[string]json.RawMessage
	}
	raw, err := os.ReadFile(filepath.Join(goldenDir, "invalid.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &examples); err != nil || len(examples) == 0 {
		t.Fatalf("negative fixtures: %v", err)
	}
	types := readGolden(t, "types")
	for _, e := range examples {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(types[e.Base], &object); err != nil {
			t.Fatalf("%s: %v", e.Base, err)
		}
		delete(object, e.Remove)
		for k, v := range e.Set {
			object[k] = v
		}
		raw, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		if err = DecodeWire(raw, goldenTypes[e.Type]()); err == nil {
			t.Errorf("%s accepted invalid payload %s", e.Type, raw)
		}
	}
}
