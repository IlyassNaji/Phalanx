package agent

import (
	"context"
	"encoding/json"

	actool "github.com/Autumn-27/norma/tool"
)

func (t *ToolSet) taskOpenVPN() actool.CoreTool {
	desc := "Manage OpenVPN tunnels for this task through PHALANX's privileged CTF tunnel manager. More than one tunnel can run at once (for a segmented lab, e.g. an audit-network tunnel and a separate OT-network tunnel), each routing only its own subnet. Use only for an operator-authorized CTF/lab and an .ovpn file already inside this task's data directory. profile_path is relative to that directory (example: i748/to-target-udponly.ovpn). The agent never receives CAP_NET_ADMIN; routes are installed by PHALANX and visible to agents sharing its network namespace. After connect, check status. Pass profile_path to status/disconnect to target one specific tunnel; omit it to see or stop every tunnel this task holds. Disconnect tunnels when finished. Never use this for arbitrary targets or bug-bounty scope."
	schema := obj(map[string]any{
		"action":       map[string]any{"type": "string", "enum": []string{"connect", "status", "disconnect"}, "description": "connect a task profile, inspect this task's tunnel(s), or disconnect"},
		"profile_path": str("Relative path to an .ovpn file under the current task's data directory. Required for connect. Optional for status/disconnect: naming a profile targets that one tunnel, omitting it covers all of this task's tunnels."),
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
