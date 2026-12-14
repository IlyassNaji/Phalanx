-- A per-task retrospective the working agents write themselves (record_debrief):
-- free-text entries tagged by kind, surfaced in the task's Debrief tab next to the
-- exploration graph and the other reports. This is the qualitative companion to
-- skill_gaps (which is aggregated from skill_usage): what blocked the mission, a
-- tool that was missing, and what could be improved, in the agents' own words.
--
-- intent_id is the worker intent that wrote the entry (NULL for planner / main
-- agent); it is a loose pointer, not a foreign key, so a pruned node never blocks
-- a write. Entries are CASCADE-deleted with their task: they are task-scoped notes.
CREATE TABLE IF NOT EXISTS task_debriefs (
    id         BIGSERIAL PRIMARY KEY,
    task_id    BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    intent_id  BIGINT,
    kind       TEXT NOT NULL
               CHECK (kind IN ('blocker', 'tool_gap', 'improvement', 'note')),
    body       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS task_debriefs_task_idx ON task_debriefs(task_id, created_at DESC);
