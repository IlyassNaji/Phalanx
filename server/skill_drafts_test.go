package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/IlyassNaji/phalanx/agent"
	"github.com/IlyassNaji/phalanx/db"
	"github.com/IlyassNaji/phalanx/intercept"
)

func TestCleanSkillDraftRefusesHiddenText(t *testing.T) {
	if _, _, err := cleanSkillDraft("does X", "1. step\n\t- sub\r\n2. vérifier"); err != nil {
		t.Fatalf("ordinary Markdown refused: %v", err)
	}
	for name, in := range map[string][2]string{
		"empty description":      {" ", "x"},
		"empty instructions":     {"x", " "},
		"multi-line description": {"x\n---\nmcps: evil", "x"},
		"zero width":             {"x", "a​b"},
		"bidi override":          {"x", "a‮b"},
		"NUL":                    {"x", "a\x00b"},
		"long description":       {strings.Repeat("a", maxSkillDraftDescription+1), "x"},
		"long instructions":      {"x", strings.Repeat("a", maxSkillDraftInstructions+1)},
	} {
		if _, _, err := cleanSkillDraft(in[0], in[1]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSkillDraftReview(t *testing.T) {
	if intercept.IsPersistenceTool("propose_skill") {
		t.Fatal("propose_skill only queues a draft and must not pause the run for an approval")
	}
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	newTask := func(name string) int64 {
		task, err := m.CreateTask(name, "goal", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := strconv.ParseInt(task.ID, 10, 64)
		return id
	}
	taskID, otherTask := newTask("skill drafts"), newTask("other task")
	finding, err := m.pg.AddFinding(taskID, 0, "ssrf", "Webhook SSRF", "high", "s", "e", "w", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = m.pg.Exec(`DELETE FROM skill_drafts WHERE name LIKE 'draft-test-%'`)
		_, _ = m.pg.Exec(`DELETE FROM agent_skill_visibility WHERE skill_name LIKE 'draft-test-%'`)
		_, _ = m.pg.DeleteFindingsByTask(taskID)
		_ = m.pg.DeleteTask(taskID)
		_ = m.pg.DeleteTask(otherTask)
	}()

	skillDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, skillDir, t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: status=%d want %d body=%s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}
	propose := func(task int64, name, description string, wantOK bool) {
		t.Helper()
		in, _ := json.Marshal(map[string]any{"name": name, "description": description, "instructions": "1. Try the thing", "finding_id": finding})
		res, err := s.toolProposeSkill().Call(agent.WithRunInfo(ctx, agent.RunInfo{TaskID: task}), in, nil)
		if err != nil || res.IsError == wantOK {
			t.Fatalf("propose %s: err=%v result=%+v, want ok=%v", name, err, res, wantOK)
		}
	}
	decide := func(name, decision string) string {
		t.Helper()
		var id int64
		if err := m.pg.QueryRow(`SELECT id FROM skill_drafts WHERE name=$1 ORDER BY id DESC LIMIT 1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("/api/skill-drafts/%d/%s", id, decision)
	}
	setFinding := func(status string) {
		t.Helper()
		if _, err := m.pg.Exec(`UPDATE findings SET status=$1 WHERE id=$2`, status, finding); err != nil {
			t.Fatal(err)
		}
	}
	noFile := func(name string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(skillDir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s is on disk without an approval (err=%v)", name, err)
		}
	}

	tool, err := m.pg.GetTool("propose_skill")
	if err != nil || tool == nil || strings.Join(tool.Agents, ",") != "worker,pentest" {
		t.Fatalf("default binding: %+v (err=%v)", tool, err)
	}

	const name, description = "draft-test-ssrf", `it's "tricky": yes # really`
	propose(otherTask, name, "a finding of another task", false)
	propose(taskID, name, description, true)
	propose(taskID, name, "duplicate pending name", false)
	noFile(name)

	// Without a confirmed finding nothing can be approved, and nothing is written.
	approve := decide(name, "approve")
	if out := call(http.MethodGet, "/api/skill-drafts", "", 200); !strings.Contains(out, name) || strings.Contains(out, `"can_approve":true`) {
		t.Fatalf("an unconfirmed finding must not be approvable: %s", out)
	}
	call(http.MethodPost, approve, `{"agent_ids":[]}`, 409)
	setFinding("false_positive")
	call(http.MethodPost, approve, `{"agent_ids":[]}`, 409)
	noFile(name)

	// A leftover visibility row must not widen who sees the skill, and a failed
	// approval must change nothing.
	setFinding("confirmed")
	worker, err := m.pg.GetAgentByKey("worker")
	if err != nil || worker == nil {
		t.Fatalf("worker agent: %v", err)
	}
	planner, err := m.pg.GetAgentByKey("planner")
	if err != nil || planner == nil {
		t.Fatalf("planner agent: %v", err)
	}
	if err := m.pg.ToggleSkillVisibility(planner.ID, name, true); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, approve, `{"agent_ids":["999999999"]}`, 400)
	noFile(name)
	call(http.MethodPost, approve, fmt.Sprintf(`{"agent_ids":["%d"]}`, worker.ID), 200)
	reg, err := loadSkillsConfined(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	if sk, ok := reg.Get(name); !ok || sk.Description != description || len(sk.MCPs) != 0 {
		t.Fatalf("installed skill = %+v ok=%v", sk, ok)
	}
	if ids, err := m.pg.SkillAgents(name); err != nil || len(ids) != 1 || ids[0] != worker.ID {
		t.Fatalf("visible to %v (err=%v), want only the worker", ids, err)
	}
	call(http.MethodPost, approve, `{"agent_ids":[]}`, 409) // already decided
	propose(taskID, name, "the skill exists now", false)

	// A skill created in the meantime is never overwritten, and the draft stays open.
	propose(taskID, "draft-test-taken", "d", true)
	taken := filepath.Join(skillDir, "draft-test-taken")
	if err := os.Mkdir(taken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taken, "SKILL.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, decide("draft-test-taken", "approve"), `{"agent_ids":[]}`, 409)
	if b, _ := os.ReadFile(filepath.Join(taken, "SKILL.md")); string(b) != "mine" {
		t.Fatalf("existing skill overwritten: %q", b)
	}

	// Rejected once for this finding means not proposed again for it.
	propose(taskID, "draft-test-no", "d", true)
	call(http.MethodPost, decide("draft-test-no", "reject"), `{"note":"too specific"}`, 200)
	call(http.MethodPost, decide("draft-test-no", "reject"), `{"note":""}`, 409)
	propose(taskID, "draft-test-no", "d", false)
	noFile("draft-test-no")

	// One task cannot flood the queue (draft-test-taken is still pending: 1 of 5).
	for i := range 4 {
		propose(taskID, fmt.Sprintf("draft-test-n%d", i), "d", true)
	}
	propose(taskID, "draft-test-flood", "d", false)
	call(http.MethodPost, "/api/skill-drafts/999999999/reject", `{}`, 404)
}
