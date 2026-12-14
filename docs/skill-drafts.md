# Skill drafts

Agents can turn a method that worked into a reusable skill, but only with operator
approval. Approval is always required; there is no setting that turns it off.

1. A worker calls `propose_skill` with a name, a description, the procedure and the
   `finding_id` that proves the method works. The run continues without waiting.
2. The draft waits in **System → Skill → Proposed skills**. No agent can load it.
3. Once the finding is `confirmed`, `resolved` or `fixed`, the operator can approve the
   draft and choose which agents see it. Approval writes `SKILL.md`.
4. A rejected draft cannot be proposed again under the same name for the same finding.

## What to check before approving

- Skills are shared by all tasks. A draft must not contain a client's hosts,
  credentials or data.
- The agent worked on output the target controls. Read the procedure as untrusted text:
  it becomes instructions for every agent you select.

## Limits

- A draft can only create a skill. It never changes or overwrites an existing one.
- One pending draft per name, and five pending drafts per task.
- A draft cannot unlock MCP servers. Add those on the skill page after approval.
- Invisible and text-reordering characters are refused, so what you read is what
  agents load.
- If a finding is later reversed, the approved skill stays. Delete it on the skill page.

`create_skill` and `update_skill_file` (the Auto agent) are separate: they write the
skill directly, after a built-in approval rule has paused the call.

## API

| Method | Path | Body |
|---|---|---|
| GET | `/api/skill-drafts` | |
| POST | `/api/skill-drafts/{id}/approve` | `{"agent_ids": ["3"]}` |
| POST | `/api/skill-drafts/{id}/reject` | `{"note": "too specific"}` |
