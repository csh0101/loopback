package e2e

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	p "github.com/csh0101/loopback/server/internal/protocol"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// i2Query inspects a database using the system SQLite reader without importing a driver into e2e.
func i2Query(s *i2Sys, path, sql string) []byte {
	s.t.Helper()
	if filepath.Dir(path) == filepath.Join(s.d.Data, "backups") {
		path = "file:" + path + "?immutable=1"
	}
	cmd := exec.Command("/usr/bin/sqlite3", "-readonly", path, sql)
	cmd.Env = s.d.env()
	b, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("SQLite inspection: %v %s", err, b)
	}
	return b
}
func TestE2E09Plaintext(t *testing.T) {
	s := i2Start(t)
	ui := s.ui()
	a := s.agent(ui, "worker")
	old := s.credential("worker").Token
	var code p.CodeResult
	ui.mustOK("", p.MethodClientsReissue, p.ClientIDParams{ClientID: a, MutationParams: p.MutationParams{RequestID: "i2-reissue"}}, &code)
	s.ctlJSON(nil, "--agent", "worker", "register", "--code", code.Code)
	id := i2Assigned(ui, a, "隐私核验")
	r := i2Next(s)
	answer := strings.Repeat("a", 48) + "-i2-private-answer"
	feedback := strings.Repeat("f", 48) + "-i2-private-feedback"
	i2Held(s, r, nil, "ask", "--question", "核验")
	ui.mustOK("", p.MethodItemsAnswer, p.ItemsAnswerParams{ItemID: id, Text: answer, ExpectedVersion: i2Version(ui, id)}, nil)
	// No idempotency key here: this fixture needs no cached copy of the returned task view.
	s.raw().mustOK(s.credential("worker").Token, p.MethodTasksSubmit, p.TasksSubmitParams{TaskID: id, Lease: r.Lease, Summary: "完成"}, nil)
	ui.mustOK("", p.MethodItemsReject, p.ItemsRejectParams{ItemID: id, Feedback: feedback, ExpectedVersion: i2Version(ui, id)}, nil)
	backup := i2Backup(s)
	db := filepath.Join(s.d.Data, "loopback.db")
	export, _ := i2Export(ui)
	creds := map[string]string{"ui token": s.uiToken, "old token": old, "token": s.credential("worker").Token, "lease": r.Lease, "reissue code": code.Code}
	scan := func(name string, b []byte) {
		t.Helper()
		for kind, secret := range creds {
			if secret == "" || bytes.Contains(b, []byte(secret)) {
				t.Fatalf("%s: plaintext %s", name, kind)
			}
		}
	}
	scan("export", export)
	var doc struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(export, &doc); err != nil {
		t.Fatal(err)
	}
	for _, item := range doc.Items {
		var exchanges []p.Exchange
		if err := json.Unmarshal(item["exchanges"], &exchanges); err != nil {
			t.Fatal(err)
		}
		for _, ex := range exchanges {
			if ex.Answer != nil && *ex.Answer == answer {
				item["exchanges"] = bytes.ReplaceAll(item["exchanges"], []byte(`"answer":"`+answer+`"`), []byte(`"answer":null`))
			}
		}
		if string(item["rework_feedback"]) == strconv.Quote(feedback) {
			delete(item, "rework_feedback")
		}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(export, &top); err != nil {
		t.Fatal(err)
	}
	top["items"] = mustJSON(t, doc.Items)
	filtered := mustJSON(t, top)
	checkBody := func(name string, b []byte) {
		t.Helper()
		if bytes.Contains(b, []byte(answer)) || bytes.Contains(b, []byte(feedback)) {
			t.Fatal("private body outside declared field:", name)
		}
	}
	checkBody("export", filtered)
	// A small fixture keeps every table on its root page. This identifies body copies in
	// unrelated pages, including older WAL frames that a logical SELECT cannot see.
	roots := map[uint32]string{}
	for _, table := range []string{"items", "exchanges"} {
		b := i2Query(s, db, fmt.Sprintf("SELECT rootpage FROM sqlite_master WHERE name='%s'", table))
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		roots[uint32(n)] = table
	}
	pageCheck := func(n uint32, b []byte) {
		t.Helper()
		table := roots[n]
		if table != "exchanges" && bytes.Contains(b, []byte(answer)) {
			t.Fatalf("answer on unexpected page %d", n)
		}
		if table != "items" && bytes.Contains(b, []byte(feedback)) {
			t.Fatalf("feedback on unexpected page %d", n)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		scan(filepath.Base(path), b)
		return b
	}
	for _, path := range []string{db, backup} {
		// Check the individual columns of each page whose business fields can contain a body.
		for table, allowed := range map[string]string{"exchanges": "answer", "items": "rework_feedback"} {
			var cols []string
			for _, line := range strings.Split(strings.TrimSpace(string(i2Query(s, path, "PRAGMA table_info("+table+")"))), "\n") {
				parts := strings.Split(line, "|")
				if len(parts) < 2 {
					t.Fatal("invalid schema")
				}
				cols = append(cols, parts[1])
			}
			if len(cols) == 0 {
				t.Fatal("missing columns", table)
			}
			var rest []string
			for _, c := range cols {
				if c != allowed {
					rest = append(rest, c)
				}
			}
			checkBody(table, i2Query(s, path, "SELECT "+strings.Join(rest, ",")+" FROM "+table))
		}
		b := read(path)
		size := int(binary.BigEndian.Uint16(b[16:18]))
		if size == 1 {
			size = 65536
		}
		for off := 0; off+size <= len(b); off += size {
			pageCheck(uint32(off/size+1), b[off:off+size])
		}
	}
	wal := read(db + "-wal")
	if len(wal) < 32 {
		t.Fatal("empty WAL")
	}
	size := int(binary.BigEndian.Uint32(wal[8:12]))
	for off := 32; off+24+size <= len(wal); off += 24 + size {
		pageCheck(binary.BigEndian.Uint32(wal[off:]), wal[off+24:off+24+size])
	}
	logs, err := filepath.Glob(filepath.Join(s.d.Data, "logs", "*"))
	if err != nil || len(logs) == 0 {
		t.Fatal("missing logs")
	}
	for _, path := range logs {
		checkBody("log", read(path))
	}
}
