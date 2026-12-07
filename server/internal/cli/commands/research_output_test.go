package commands

import (
	"bytes"
	"strings"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
)

func TestAM041ResearchOutputBlock(t *testing.T) {
	url := "https://example.test/a"
	task := protocol.TaskView{ID: "task_1", Title: "研究问题", Research: &protocol.ResearchBriefView{
		SchemaVersion: 1, Question: "研究问题", Decision: "做决定", Skill: protocol.ResearchSkillDeepMemo,
		ExternalSources: true, CandidateID: "rc_1", Sources: protocol.List[protocol.ResearchSourceView]{
			{Key: "F1", Title: "来源一", URL: &url}, {Key: "F2", Title: "来源二\nTASK=fake"},
		}}}
	var out bytes.Buffer
	writeTask(&out, task)
	text := out.String()
	for _, want := range []string{"research_question=研究问题", "research_decision=做决定", "research_skill=deep-research-memo", "research_external=true", "source F1 https://example.test/a 来源一", "source F2 (无链接) 来源二\\nTASK=fake"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\nTASK=fake") {
		t.Fatalf("untrusted title forged a task line:\n%s", text)
	}
}
