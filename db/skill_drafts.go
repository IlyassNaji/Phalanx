package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// maxPendingSkillDraftsPerTask keeps one looping run from flooding the review queue.
const maxPendingSkillDraftsPerTask = 5

var (
	ErrSkillDraftNotFound    = errors.New("skill draft not found")
	ErrSkillDraftDecided     = errors.New("skill draft was already approved or rejected")
	ErrSkillDraftUnconfirmed = errors.New("the finding behind this draft is not confirmed")
	ErrSkillDraftNoFinding   = errors.New("no such finding in this task")
	ErrSkillDraftDuplicate   = errors.New("a draft with this name is already waiting for review")
	ErrSkillDraftRefused     = errors.New("the operator already rejected this skill for this finding")
	ErrSkillDraftLimit       = errors.New("this task already has the maximum number of drafts waiting for review")
	ErrSkillDraftAgent       = errors.New("unknown agent")
)

// SkillDraft is a skill an agent proposed, with the finding that backs it.
type SkillDraft struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Instructions  string    `json:"instructions"`
	FindingID     int64     `json:"finding_id"` // 0 = the finding was deleted
	FindingName   string    `json:"finding_name"`
	FindingStatus string    `json:"finding_status"`
	TaskID        int64     `json:"task_id"`
	Status        string    `json:"status"` // pending | approved | rejected
	Note          string    `json:"note"`
	CanApprove    bool      `json:"can_approve"`
	CreatedAt     time.Time `json:"created_at"`
}

// ProposeSkillDraft queues a draft for review. taskID is the proposing run's task
// and the finding must belong to it; 0 (a chat session) takes the finding's task.
func (d *DB) ProposeSkillDraft(ctx context.Context, taskID, findingID int64, name, description, instructions string) (int64, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// Serialize proposals, so parallel workers cannot pass the checks together.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(7337741012)`); err != nil {
		return 0, err
	}
	var findingTask sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT task_id FROM findings WHERE id=$1`, findingID).Scan(&findingTask)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && taskID != 0 && findingTask.Int64 != taskID) {
		return 0, ErrSkillDraftNoFinding
	}
	if err != nil {
		return 0, err
	}
	taskID = findingTask.Int64
	var duplicate, refused bool
	var pending int
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(bool_or(status='pending' AND name=$1), false),
		       COALESCE(bool_or(status='rejected' AND name=$1 AND finding_id=$2), false),
		       COUNT(*) FILTER (WHERE status='pending' AND task_id=$3)
		FROM skill_drafts`, name, findingID, taskID).Scan(&duplicate, &refused, &pending); err != nil {
		return 0, err
	}
	switch {
	case duplicate:
		return 0, ErrSkillDraftDuplicate
	case refused:
		return 0, ErrSkillDraftRefused
	case pending >= maxPendingSkillDraftsPerTask:
		return 0, ErrSkillDraftLimit
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO skill_drafts(name,description,instructions,finding_id,task_id)
		VALUES($1,$2,$3,$4,NULLIF($5::bigint,0)) RETURNING id`,
		name, description, instructions, findingID, taskID).Scan(&id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// can_approve uses the statuses that also yield a positive lesson (lessons.go).
const skillDraftSelect = `
	SELECT sd.id, sd.name, sd.description, sd.instructions, COALESCE(sd.finding_id,0),
	       COALESCE(NULLIF(f.name,''), f.vulnclass, ''), COALESCE(f.status,''),
	       COALESCE(sd.task_id,0), sd.status, sd.note, sd.created_at,
	       sd.status='pending' AND COALESCE(f.status,'') IN ('confirmed','resolved','fixed')
	FROM skill_drafts sd LEFT JOIN findings f ON f.id=sd.finding_id`

func scanSkillDraft(scan func(...any) error) (*SkillDraft, error) {
	s := &SkillDraft{}
	err := scan(&s.ID, &s.Name, &s.Description, &s.Instructions, &s.FindingID, &s.FindingName,
		&s.FindingStatus, &s.TaskID, &s.Status, &s.Note, &s.CreatedAt, &s.CanApprove)
	return s, err
}

// PendingSkillDrafts returns the review queue, newest first.
func (d *DB) PendingSkillDrafts(ctx context.Context) ([]*SkillDraft, error) {
	rows, err := d.QueryContext(ctx, skillDraftSelect+` WHERE sd.status='pending' ORDER BY sd.id DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*SkillDraft{}
	for rows.Next() {
		s, err := scanSkillDraft(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// lockPendingSkillDraft loads a draft and holds its row until the transaction ends,
// so two decisions on the same draft cannot both succeed.
func lockPendingSkillDraft(ctx context.Context, tx *sql.Tx, id int64) (*SkillDraft, error) {
	s, err := scanSkillDraft(tx.QueryRowContext(ctx, skillDraftSelect+` WHERE sd.id=$1 FOR UPDATE OF sd`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSkillDraftNotFound
	}
	if err != nil {
		return nil, err
	}
	if s.Status != "pending" {
		return nil, ErrSkillDraftDecided
	}
	return s, nil
}

// ApproveSkillDraft turns a pending draft into a skill visible to agentIDs only.
// install writes the skill file and returns how to remove it again: it runs inside
// the transaction, so a failed write leaves the draft pending, and a failed commit
// leaves no file behind.
func (d *DB) ApproveSkillDraft(ctx context.Context, id int64, agentIDs []int64, install func(*SkillDraft) (undo func(), err error)) (*SkillDraft, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	s, err := lockPendingSkillDraft(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if !s.CanApprove {
		return nil, ErrSkillDraftUnconfirmed
	}
	// A row left over for this name would expose the skill to an agent the operator
	// did not choose.
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_skill_visibility WHERE skill_name=$1`, s.Name); err != nil {
		return nil, err
	}
	for _, agentID := range agentIDs {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO agent_skill_visibility(agent_id,skill_name,enabled)
			SELECT id,$2,true FROM agents WHERE id=$1
			ON CONFLICT (agent_id,skill_name) DO UPDATE SET enabled=true`, agentID, s.Name)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, fmt.Errorf("%w: %d", ErrSkillDraftAgent, agentID)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE skill_drafts SET status='approved', decided_at=now() WHERE id=$1`, id); err != nil {
		return nil, err
	}
	undo, err := install(s)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		undo()
		return nil, err
	}
	return s, nil
}

// RejectSkillDraft closes a pending draft. The note is kept with it.
func (d *DB) RejectSkillDraft(ctx context.Context, id int64, note string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := lockPendingSkillDraft(ctx, tx, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE skill_drafts SET status='rejected', note=$2, decided_at=now() WHERE id=$1`, id, note); err != nil {
		return err
	}
	return tx.Commit()
}
