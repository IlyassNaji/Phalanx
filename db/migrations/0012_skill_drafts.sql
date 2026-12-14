-- Skills an agent proposes from its own work (propose_skill). A draft is inert:
-- no agent loads it, and it becomes a skill file only when the operator approves
-- it (db/skill_drafts.go). Approval also requires the finding behind the draft to
-- be confirmed, so finding_id is the evidence link and not just a label.
--
-- finding_id and task_id are SET NULL on delete: the draft stays readable, but
-- without its finding it can only be rejected.
CREATE TABLE IF NOT EXISTS skill_drafts (
    id           BIGSERIAL PRIMARY KEY,
    name         TEXT NOT NULL,
    description  TEXT NOT NULL,
    instructions TEXT NOT NULL,
    finding_id   BIGINT REFERENCES findings(id) ON DELETE SET NULL,
    task_id      BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    status       TEXT NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'approved', 'rejected')),
    note         TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    decided_at   TIMESTAMPTZ
);
-- One open proposal per skill name, so the operator never picks between two.
CREATE UNIQUE INDEX IF NOT EXISTS uq_skill_drafts_pending_name ON skill_drafts(name) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_skill_drafts_status ON skill_drafts(status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_skill_drafts_task ON skill_drafts(task_id);
CREATE INDEX IF NOT EXISTS idx_skill_drafts_finding ON skill_drafts(finding_id);
