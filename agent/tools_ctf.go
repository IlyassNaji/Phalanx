package agent

import (
	"context"
	"encoding/json"

	actool "github.com/Autumn-27/norma/tool"
)

func (t *ToolSet) taskOpenVPN() actool.CoreTool {
	desc := "Manage one OpenVPN tunnel for this task through PHALANX's privileged CTF tunnel manager. Use only for an operator-authorized CTF/lab and an .ovpn file already inside this task's data directory. profile_path is relative to that directory (example: i748/to-target-udponly.ovpn). The agent never receives CAP_NET_ADMIN; the route is installed by PHALANX and is visible to agents sharing its network namespace. Check status after connect and disconnect the task tunnel when finished. Never use this for arbitrary targets or bug-bounty scope."
	schema := obj(map[string]any{
		"action":       map[string]any{"type": "string", "enum": []string{"connect", "status", "disconnect"}, "description": "connect a task profile, inspect this task's tunnel, or disconnect it"},
		"profile_path": str("For connect only: relative path to an .ovpn file under the current task's data directory"),
	}, "action")
	return t.writeExpTool("task_openvpn", desc, schema, func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
		if t.taskVPN == nil {
			return actool.Errorf("task_openvpn is unavailable for this agent; only the task's Main agent can manage task VPNs"), nil
		}
		var req struct {
			Action      string `json:"action"`
			ProfilePath string `json:"profile_path"`
		}
		if err := json.Unmarshal(in, &req); err != nil {
			return actool.Errorf("invalid task_openvpn input"), nil
		}
		result, err := t.taskVPN(ctx, t.taskID, req.Action, req.ProfilePath)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		return jsonResult(result)
	})
}
