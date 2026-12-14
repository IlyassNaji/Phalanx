package server

import (
	"os/exec"
	"strings"
	"testing"
)

func TestCTFConnectionReason(t *testing.T) {
	start := func() (*CTFManager, *exec.Cmd) {
		t.Helper()
		cmd := exec.Command("sleep", "30")
		if err := cmd.Start(); err != nil {
			t.Skipf("sleep is unavailable: %v", err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		m := newCTFManager(t.TempDir(), nil)
		m.cmd, m.state.Status = cmd, "connecting"
		return m, cmd
	}
	want := func(m *CTFManager, status, message string) {
		t.Helper()
		if s := m.snapshot(); s.Status != status || !strings.Contains(s.Message, message) {
			t.Fatalf("state = %s %q, want %s containing %q", s.Status, s.Message, status, message)
		}
	}

	// A server that never answers: the reason shows at once and survives the deadline.
	m, cmd := start()
	m.consumeOpenVPNLine(cmd, "2026-12-14 17:45:55 UDPv4 link remote: [AF_INET]192.0.2.10:1337")
	want(m, "connecting", "No reply yet from 192.0.2.10:1337 (UDP)")
	m.giveUp(cmd)
	want(m, "error", "Could not connect within 60 seconds. No reply yet from 192.0.2.10:1337")

	// A server that drops the connection, then one that rejects the profile for good.
	m, cmd = start()
	m.consumeOpenVPNLine(cmd, "Connection reset, restarting [0]")
	want(m, "connecting", "closes the connection immediately")
	m.consumeOpenVPNLine(cmd, "AUTH: Received control message: AUTH_FAILED")
	want(m, "error", "rejected this profile")

	// A connected tunnel is not ended by a late deadline, and a lost one is reported.
	m, cmd = start()
	m.consumeOpenVPNLine(cmd, "Initialization Sequence Completed")
	m.giveUp(cmd)
	want(m, "connected", "")
	m.consumeOpenVPNLine(cmd, "SIGUSR1[soft,ping-restart] received, process restarting")
	want(m, "connecting", "connection was lost")
	if m.snapshot().ConnectedAt != nil || m.deadline == nil {
		t.Fatal("a lost tunnel must clear connected_at and start a new deadline")
	}
	m.disconnect()
	if m.deadline != nil {
		t.Fatal("disconnect must stop the deadline")
	}
}
