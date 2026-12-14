package server

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// OpenVPN retries forever and reports why only in its log. This file turns that log
// into a reason the CTF page can show, and ends an attempt that gets nowhere.

const ctfConnectTimeout = 60 * time.Second

var vpnRemoteRE = regexp.MustCompile(`(UDP|TCP)\S* link remote: \[[^\]]*\](\S+)`)

// vpnReason explains one OpenVPN log line, or returns "" when the line says nothing
// about a failing connection. fatal means that a retry cannot help.
func vpnReason(line string) (reason string, fatal bool) {
	if m := vpnRemoteRE.FindStringSubmatch(line); m != nil {
		return "No reply yet from " + m[2] + " (" + m[1] + "). The profile may be out of date, or your network may block this port", false
	}
	lower := strings.ToLower(line)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(lower, part) {
				return true
			}
		}
		return false
	}
	switch {
	case has("auth_failed"):
		return "The VPN server rejected this profile. Download a new one and upload it", true
	case has("verify error", "certificate has expired", "certificate verify failed"):
		return "The certificate check failed. Download a new profile and upload it", false
	case has("tls-crypt unwrap error", "packet hmac authentication failed"):
		return "The key in this profile does not match the server. Download a new profile and upload it", false
	case has("cannot resolve host address"):
		return "The VPN server name could not be resolved. Check the internet connection and DNS", false
	case has("connection refused"):
		return "The VPN server refused the connection. It may be down, or the port may be wrong", false
	case has("network is unreachable", "no route to host"):
		return "The VPN server is unreachable from this network", false
	case has("connection reset, restarting"):
		return "The VPN server closes the connection immediately. The profile may be out of date", false
	case has("tls: initial packet from"):
		return "The VPN server replied; negotiating the connection", false
	}
	return "", false
}

func (m *CTFManager) startDeadlineLocked(cmd *exec.Cmd) {
	m.stopDeadlineLocked()
	m.deadline = time.AfterFunc(ctfConnectTimeout, func() { m.giveUp(cmd) })
}

func (m *CTFManager) stopDeadlineLocked() {
	if m.deadline != nil {
		m.deadline.Stop()
		m.deadline = nil
	}
}

// giveUp ends an attempt that is still not connected at the deadline.
func (m *CTFManager) giveUp(cmd *exec.Cmd) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != cmd || m.state.Status != "connecting" {
		return
	}
	m.failLocked(cmd, "Could not connect within 60 seconds. "+m.state.Message)
	_ = m.saveLocked()
}

func (m *CTFManager) failLocked(cmd *exec.Cmd, message string) {
	m.stopDeadlineLocked()
	m.state.Status = "error"
	m.state.Message = message
	_ = cmd.Process.Signal(os.Interrupt)
}
