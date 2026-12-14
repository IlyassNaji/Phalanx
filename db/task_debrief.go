package db

import (
	"context"
	"errors"
	"strings"
	"time"
)

// maxDebriefBodyRunes caps one entry so a looping run cannot flood the table; the
// body is truncated rather than rejected, since a cut note is still useful.
const maxDebriefBodyRunes = 4000

// maxTaskDebriefs caps entries per task for the same reason.
const maxTaskDebriefs = 200

// DebriefKinds are the allowed entry kinds, mirrored by the migration CHECK.
var DebriefKinds = map[string]bool{
	"blocker":     true, // what stopped the mission
	"tool_gap":    true, // a tool or capability the agent needed but lacked
	"improvement": true, // how a tool or the workflow could be better
	"note":        true, // any other reflection
}

// ErrTaskDebriefLimit is returned when a task already holds maxTaskDebriefs entries.
var ErrTaskDebriefLimit = errors.New("this task already has the maximum number of debrief entries")

// TaskDebrief is one retrospective note an agent wrote about a task: what blocked
// the mission, a tool that was missing, or an improvement idea, in its own words.
type TaskDebrief struct {
	ID        int64     `json:"id"`
	TaskID    int64     `json:"task_id"`
	IntentID  int64     `json:"intent_id"` // 0 = not a worker intent (planner / main agent)
	Kind      string    `json:"kind"`      // blocker | tool_gap | improvement | note
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// AddTaskDebrief appends one entry. kind must be a DebriefKinds key; body is
// trimmed and rune-capped. It returns the new entry id.
func (d *DB) AddTaskDebrief(ctx context.Context, taskID, intentID int64, kind, body string) (int64, error) {
	kind = strings.TrimSpace(kind)
	if !DebriefKinds[kind] {
		return 0, errors.New("unknown debrief kind: " + kind)
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return 0, errors.New("debrief body is empty")
	}
	if r := []rune(body); len(r) > maxDebriefBodyRunes {
		body = string(r[:maxDebriefBodyRunes])
	}
	var count int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_debriefs WHERE task_id=$1`, taskID).Scan(&count); err != nil {
		return 0, err
	}
	if count >= maxTaskDebriefs {
		return 0, ErrTaskDebriefLimit
	}
	var id int64
	err := d.QueryRowContext(ctx, `
		INSERT INTO task_debriefs(task_id, intent_id, kind, body)
		VALUES ($1, $2, $3, $4) RETURNING id`,
		taskID, nullIfZero(intentID), kind, body).Scan(&id)
	return id, err
}

// TaskDebriefs returns a task's entries, newest first.
func (d *DB) TaskDebriefs(ctx context.Context, taskID int64) ([]TaskDebrief, error) {
	rows, err := d.QueryContext(ctx, `
		SELECT id, task_id, COALESCE(intent_id, 0), kind, body, created_at
		FROM task_debriefs WHERE task_id=$1 ORDER BY created_at DESC, id DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskDebrief{}
	for rows.Next() {
		var e TaskDebrief
		if err := rows.Scan(&e.ID, &e.TaskID, &e.IntentID, &e.Kind, &e.Body, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteTaskDebrief removes one entry (operator cleanup). A missing id is not an error.
func (d *DB) DeleteTaskDebrief(ctx context.Context, id int64) error {
	_, err := d.ExecContext(ctx, `DELETE FROM task_debriefs WHERE id=$1`, id)
	return err
}
