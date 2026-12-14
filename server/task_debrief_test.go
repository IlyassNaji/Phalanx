package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/IlyassNaji/phalanx/agent"
	"github.com/IlyassNaji/phalanx/db"
)

func debriefResultText(r actool.Result) string {
	if len(r.Content) == 0 {
		return ""
	}
	return r.Content[0].Text
}

func TestTaskDebrief(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()

	task, err := m.CreateTask("debrief task", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)
	defer func() { _ = m.pg.DeleteTask(taskID) }() // CASCADE removes its debriefs

	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}

	record := func(taskID, intentID int64, kind, body string, wantOK bool) string {
		t.Helper()
		in, _ := json.Marshal(map[string]any{"kind": kind, "body": body})
		rc := ctx
		if taskID != 0 {
			rc = agent.WithRunInfo(ctx, agent.RunInfo{TaskID: taskID, IntentID: intentID})
		}
		res, err := s.toolRecordDebrief().Call(rc, in, nil)
		if err != nil {
			t.Fatalf("record_debrief call error: %v", err)
		}
		if res.IsError == wantOK {
			t.Fatalf("record_debrief(%q,%q) IsError=%v, want ok=%v: %s", kind, body, res.IsError, wantOK, debriefResultText(res))
		}
		return debriefResultText(res)
	}

	// Accepted kinds.
	record(taskID, 7, "blocker", "The target's login had a WAF I could not fingerprint.", true)
	record(taskID, 0, "tool_gap", "Wanted a tool to diff two HTTP responses byte for byte.", true)
	record(taskID, 0, "improvement", "list_findings should page; it truncated silently.", true)

	// Rejected: unknown kind, empty body, and no task context.
	record(taskID, 0, "rant", "not a valid kind", false)
	record(taskID, 0, "note", "   ", false)
	record(0, 0, "note", "no task in a chat session", false)

	// The HTTP list returns the three accepted entries, newest first.
	call := func(method, path string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: status=%d want %d body=%s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}
	body := call("GET", "/api/tasks/"+task.ID+"/debrief", http.StatusOK)
	var entries []db.TaskDebrief
	if err := json.Unmarshal([]byte(body), &entries); err != nil {
		t.Fatalf("decode debrief list: %v (%s)", err, body)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3: %s", len(entries), body)
	}
	if entries[0].Kind != "improvement" {
		t.Errorf("newest entry kind=%q, want improvement (newest first)", entries[0].Kind)
	}
	if entries[2].Kind != "blocker" || entries[2].IntentID != 7 {
		t.Errorf("oldest entry = %+v, want kind=blocker intent=7", entries[2])
	}

	// Delete one and confirm it is gone.
	call("DELETE", "/api/tasks/debrief/"+strconv.FormatInt(entries[0].ID, 10), http.StatusOK)
	body = call("GET", "/api/tasks/"+task.ID+"/debrief", http.StatusOK)
	if n := strings.Count(body, `"id"`); n != 2 {
		t.Fatalf("after delete, got %d entries, want 2: %s", n, body)
	}
}
