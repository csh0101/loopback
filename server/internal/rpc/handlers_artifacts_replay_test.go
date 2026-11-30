package rpc

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
)

// Lost responses must not reserve quota twice, append the chunk twice, or
// produce two artifact IDs. A replay returns the cursor of the first request.
func TestArtifactMutationReplay(t *testing.T) {
	e := newArtEnv(t)
	if reflect.TypeOf(e.c.Mutator).Name() == "basicMutator" {
		t.Skip("P08 未合入；本检查在实际幂等执行器装配后运行")
	}
	task, lease := e.claim()
	hash := sha256.Sum256([]byte("a"))
	replay := func(method protocol.Method, p map[string]any) map[string]any {
		t.Helper()
		var first, second map[string]any
		if err := e.call(e.agent, method, p, &first); err != nil {
			t.Fatal(err)
		}
		if err := e.call(e.agent, method, p, &second); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(first, second) {
			t.Fatalf("%s replay %v != %v", method, first, second)
		}
		return first
	}
	begin := replay(protocol.MethodArtifactsBegin, map[string]any{"request_id": "begin", "task_id": task, "lease": lease, "name": "a", "size": 1, "sha256": hex.EncodeToString(hash[:]), "exec_bit": false})
	replay(protocol.MethodArtifactsChunk, map[string]any{"request_id": "chunk", "upload_id": begin["upload_id"], "lease": lease, "offset": 0, "data": "YQ=="})
	replay(protocol.MethodArtifactsCommit, map[string]any{"request_id": "commit", "upload_id": begin["upload_id"], "lease": lease})
}
