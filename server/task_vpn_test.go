package server

import (
	"testing"
)

// fakeTunnel injects a connected tunnel without spawning openvpn, so the
// multi-tunnel accounting can be tested without TUN or the openvpn binary.
func (m *TaskVPNManager) fakeTunnel(taskID int64, profile string) {
	key := tunKey(taskID, profile)
	m.tunnels[key] = &taskVPNTunnel{
		taskID:  taskID,
		profile: profile,
		key:     key,
		state:   TaskVPNState{TaskID: taskID, ProfilePath: profile, Status: "connected"},
		// cmd left nil: disconnectOne takes the no-process branch and just removes it.
	}
}

func TestTunKeyAndCanon(t *testing.T) {
	if tunKey(24, "a.ovpn") == tunKey(24, "b.ovpn") {
		t.Fatal("different profiles must produce different keys")
	}
	if tunKey(24, "a.ovpn") == tunKey(25, "a.ovpn") {
		t.Fatal("different tasks must produce different keys")
	}
	// canon matches what readTaskProfile stores: ToSlash(Clean(relPath)).
	if got := canonProfilePath("  i1/./x.ovpn "); got != "i1/x.ovpn" {
		t.Fatalf("canonProfilePath = %q, want i1/x.ovpn", got)
	}
}

func TestConfigPathPerProfile(t *testing.T) {
	m := newTaskVPNManager(t.TempDir(), t.TempDir(), nil)
	a := m.configPathFor(24, "audit.ovpn")
	b := m.configPathFor(24, "ot.ovpn")
	if a == b {
		t.Fatalf("two profiles in one task must get distinct config paths; both = %s", a)
	}
}

func TestMultiTunnelStatusAndDisconnect(t *testing.T) {
	m := newTaskVPNManager(t.TempDir(), t.TempDir(), nil)
	m.fakeTunnel(24, "audit.ovpn")
	m.fakeTunnel(24, "ot.ovpn")
	m.fakeTunnel(99, "other.ovpn")

	// status with no profile lists exactly this task's tunnels.
	list, ok := m.status(24, "").([]TaskVPNState)
	if !ok || len(list) != 2 {
		t.Fatalf("status(24,\"\") = %#v, want 2 states", m.status(24, ""))
	}

	// status with a profile returns that one, connected.
	one, ok := m.status(24, "ot.ovpn").(TaskVPNState)
	if !ok || one.Status != "connected" || one.ProfilePath != "ot.ovpn" {
		t.Fatalf("status(24,ot) = %#v, want connected ot.ovpn", m.status(24, "ot.ovpn"))
	}

	// unknown profile reports disconnected, not another task's tunnel.
	miss, ok := m.status(24, "missing.ovpn").(TaskVPNState)
	if !ok || miss.Status != "disconnected" {
		t.Fatalf("status(24,missing) = %#v, want disconnected", m.status(24, "missing.ovpn"))
	}

	// disconnect one profile leaves the task's other tunnel up.
	if st, ok := m.disconnect(24, "audit.ovpn").(TaskVPNState); !ok || st.ProfilePath != "audit.ovpn" {
		t.Fatalf("disconnect(24,audit) = %#v", m.disconnect(24, "audit.ovpn"))
	}
	if left, _ := m.status(24, "").([]TaskVPNState); len(left) != 1 {
		t.Fatalf("after disconnecting audit, task 24 should have 1 tunnel, got %d", len(left))
	}

	// disconnect with no profile stops the rest of the task's tunnels only.
	if _, ok := m.disconnect(24, "").([]TaskVPNState); !ok {
		t.Fatalf("disconnect(24,\"\") should return a slice")
	}
	if left, _ := m.status(24, "").([]TaskVPNState); len(left) != 0 {
		t.Fatalf("task 24 should have no tunnels after disconnect-all, got %d", len(left))
	}
	// task 99 is untouched by task 24's disconnects.
	if other, _ := m.status(99, "").([]TaskVPNState); len(other) != 1 {
		t.Fatalf("task 99 should still have its tunnel, got %d", len(other))
	}
}
