package server

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ctfProfileLimit = 1 << 20
	ctfTextLimit    = 4096
)

type CTFFlag struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Value  string    `json:"value"`
	Notes  string    `json:"notes,omitempty"`
	Lab    string    `json:"lab_name,omitempty"`
	Target string    `json:"target,omitempty"`
	Found  time.Time `json:"found_at"`
}

type CTFState struct {
	ProfileName   string     `json:"profile_name,omitempty"`
	ProfileLoaded bool       `json:"profile_loaded"`
	Status        string     `json:"status"`
	Message       string     `json:"message,omitempty"`
	ConnectedAt   *time.Time `json:"connected_at,omitempty"`
	LabName       string     `json:"lab_name,omitempty"`
	Target        string     `json:"target,omitempty"`
	Notes         string     `json:"notes,omitempty"`
	Flags         []CTFFlag  `json:"flags"`
	VPNReady      bool       `json:"vpn_ready"`
	Stealth       bool       `json:"stealth"` // when set, new CTF tasks carry the stealth directive
}

type CTFManager struct {
	mu          sync.Mutex
	dir         string
	profilePath string
	statePath   string
	state       CTFState
	cmd         *exec.Cmd
	deadline    *time.Timer // gives up on a connection attempt; see ctf_reason.go
}

func newCTFManager(keyDir string, ctx context.Context) *CTFManager {
	dir := filepath.Join(keyDir, "ctf")
	m := &CTFManager{
		dir:         dir,
		profilePath: filepath.Join(dir, "client.ovpn"),
		statePath:   filepath.Join(dir, "state.json"),
		state:       CTFState{Status: "disconnected", Flags: []CTFFlag{}},
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.state.Message = "Cannot create private CTF storage directory"
		return m
	}
	_ = os.Chmod(dir, 0o700)
	if raw, err := os.ReadFile(m.statePath); err == nil {
		var saved CTFState
		if json.Unmarshal(raw, &saved) == nil {
			m.state = saved
			if m.state.Flags == nil {
				m.state.Flags = []CTFFlag{}
			}
		}
	}
	m.state.Status = "disconnected"
	m.state.ConnectedAt = nil
	m.state.Message = ""
	if _, err := os.Stat(m.profilePath); err != nil {
		m.state.ProfileLoaded = false
	}
	_ = m.saveLocked()
	if ctx != nil {
		go func() {
			<-ctx.Done()
			m.disconnect()
		}()
	}
	return m
}

func (m *CTFManager) snapshot() CTFState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *CTFManager) snapshotLocked() CTFState {
	out := cloneCTFState(m.state)
	_, openVPNErr := exec.LookPath("openvpn")
	_, tunErr := os.Stat("/dev/net/tun")
	out.VPNReady = openVPNErr == nil && tunErr == nil
	return out
}

func cloneCTFState(state CTFState) CTFState {
	state.Flags = append([]CTFFlag(nil), state.Flags...)
	return state
}

func (m *CTFManager) saveLocked() error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(m.dir, ".state-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, m.statePath)
}

func (m *CTFManager) uploadProfile(name string, content []byte) (CTFState, error) {
	clean, err := sanitizeOVPN(string(content))
	if err != nil {
		return CTFState{}, err
	}
	if len(name) > 180 {
		name = name[:180]
	}
	name = filepath.Base(strings.TrimSpace(name))
	if name == "." || name == string(filepath.Separator) || name == "" {
		name = "client.ovpn"
	}
	if !strings.EqualFold(filepath.Ext(name), ".ovpn") {
		return CTFState{}, errors.New("upload an .ovpn profile")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != nil {
		return CTFState{}, errors.New("disconnect the current VPN before replacing its profile")
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return CTFState{}, err
	}
	if err := os.WriteFile(m.profilePath, []byte(clean), 0o600); err != nil {
		return CTFState{}, err
	}
	_ = os.Chmod(m.profilePath, 0o600)
	m.state.ProfileName = name
	m.state.ProfileLoaded = true
	m.state.Status = "disconnected"
	m.state.Message = ""
	m.state.ConnectedAt = nil
	if err := m.saveLocked(); err != nil {
		return CTFState{}, err
	}
	return m.snapshotLocked(), nil
}

func (m *CTFManager) connect() (CTFState, error) {
	m.mu.Lock()
	if !m.state.ProfileLoaded {
		m.mu.Unlock()
		return CTFState{}, errors.New("upload an OpenVPN profile first")
	}
	if m.cmd != nil {
		state := m.snapshotLocked()
		m.mu.Unlock()
		return state, nil
	}
	if _, err := exec.LookPath("openvpn"); err != nil {
		m.state.Status = "error"
		m.state.Message = "OpenVPN is not installed in the PHALANX runtime"
		_ = m.saveLocked()
		state := m.snapshotLocked()
		m.mu.Unlock()
		return state, nil
	}
	if _, err := os.Stat("/dev/net/tun"); err != nil {
		m.state.Status = "error"
		m.state.Message = "TUN is unavailable; enable the PHALANX CTF Docker Compose overlay and host TUN device"
		_ = m.saveLocked()
		state := m.snapshotLocked()
		m.mu.Unlock()
		return state, nil
	}
	cmd := exec.Command("openvpn", "--config", m.profilePath, "--verb", "3", "--pull-filter", "ignore", "redirect-gateway")
	setOpenVPNParentDeath(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.mu.Unlock()
		return CTFState{}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		m.mu.Unlock()
		return CTFState{}, err
	}
	if err := cmd.Start(); err != nil {
		m.state.Status = "error"
		m.state.Message = safeCTFMessage(err.Error())
		_ = m.saveLocked()
		state := m.snapshotLocked()
		m.mu.Unlock()
		return state, nil
	}
	m.cmd = cmd
	m.state.Status = "connecting"
	m.state.Message = "Starting the VPN tunnel"
	m.state.ConnectedAt = nil
	m.startDeadlineLocked(cmd)
	_ = m.saveLocked()
	state := m.snapshotLocked()
	m.mu.Unlock()
	go m.watchOpenVPN(cmd, stdout, stderr)
	return state, nil
}

func (m *CTFManager) watchOpenVPN(cmd *exec.Cmd, stdout, stderr io.Reader) {
	var readers sync.WaitGroup
	readers.Add(2)
	for _, stream := range []io.Reader{stdout, stderr} {
		go func(r io.Reader) {
			defer readers.Done()
			scanner := bufio.NewScanner(r)
			scanner.Buffer(make([]byte, 4096), 64*1024)
			for scanner.Scan() {
				m.consumeOpenVPNLine(cmd, scanner.Text())
			}
		}(stream)
	}
	readers.Wait()
	err := cmd.Wait()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != cmd {
		return
	}
	m.cmd = nil
	m.stopDeadlineLocked()
	if m.state.Status != "error" {
		m.state.Status = "error"
		if err != nil {
			m.state.Message = "OpenVPN exited: " + safeCTFMessage(err.Error())
		} else {
			m.state.Message = "OpenVPN exited unexpectedly"
		}
	}
	_ = m.saveLocked()
}

func (m *CTFManager) consumeOpenVPNLine(cmd *exec.Cmd, line string) {
	line = safeCTFMessage(line)
	if line == "" {
		return
	}
	lower := strings.ToLower(line)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != cmd {
		return
	}
	if strings.Contains(line, "Initialization Sequence Completed") {
		m.state.Status = "connected"
		m.state.Message = "VPN tunnel is connected"
		now := time.Now().UTC()
		m.state.ConnectedAt = &now
		m.stopDeadlineLocked()
		_ = m.saveLocked()
		return
	}
	if m.state.Status == "connected" && strings.Contains(lower, "process restarting") {
		m.state.Status = "connecting"
		m.state.Message = "The VPN connection was lost; reconnecting"
		m.state.ConnectedAt = nil
		m.startDeadlineLocked(cmd)
		_ = m.saveLocked()
		return
	}
	if reason, fatal := vpnReason(line); reason != "" && m.state.Status == "connecting" {
		m.state.Message = reason
		if fatal {
			m.failLocked(cmd, reason)
		}
		_ = m.saveLocked()
		return
	}
	if strings.Contains(lower, "options error") || strings.Contains(lower, "cannot open tun/tap") || strings.Contains(lower, "exiting due to fatal error") {
		m.state.Status = "error"
		m.state.Message = line
		_ = m.saveLocked()
		_ = cmd.Process.Signal(os.Interrupt)
	}
}

func (m *CTFManager) disconnect() CTFState {
	m.mu.Lock()
	cmd := m.cmd
	m.cmd = nil
	m.stopDeadlineLocked()
	m.state.Status = "disconnected"
	m.state.Message = ""
	m.state.ConnectedAt = nil
	_ = m.saveLocked()
	state := m.snapshotLocked()
	m.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		// OpenVPN handles SIGINT by removing its tunnel interface and routes.
		_ = cmd.Process.Signal(os.Interrupt)
	}
	return state
}

// setStealth toggles stealth mode. It is a persisted preference, not an action:
// it changes nothing on its own, but while on, the CTF task created from this page
// carries a stealth directive that asks the agents to keep a low profile and leave
// no traces. It does not enforce anything at the tool layer.
func (m *CTFManager) setStealth(on bool) (CTFState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.Stealth = on
	if err := m.saveLocked(); err != nil {
		return CTFState{}, err
	}
	return m.snapshotLocked(), nil
}

func (m *CTFManager) updateLab(name, target, notes string) (CTFState, error) {
	name, target, notes = strings.TrimSpace(name), strings.TrimSpace(target), strings.TrimSpace(notes)
	if len(name) > 120 || len(target) > 255 || len(notes) > ctfTextLimit {
		return CTFState{}, errors.New("lab name, target, or notes exceed the allowed length")
	}
	if target != "" && !validCTFTarget(target) {
		return CTFState{}, errors.New("target must be an IP address, CIDR range, or fully qualified hostname")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.LabName, m.state.Target, m.state.Notes = name, target, notes
	if err := m.saveLocked(); err != nil {
		return CTFState{}, err
	}
	return m.snapshotLocked(), nil
}

func (m *CTFManager) addFlag(title, value, notes, lab, target string) (CTFState, error) {
	title, value, notes = strings.TrimSpace(title), strings.TrimSpace(value), strings.TrimSpace(notes)
	lab, target = strings.TrimSpace(lab), strings.TrimSpace(target)
	if value == "" || len(value) > ctfTextLimit || len(title) > 120 || len(notes) > ctfTextLimit {
		return CTFState{}, errors.New("flag value is required and flag fields must fit the size limits")
	}
	if len(lab) > 120 || len(target) > 255 {
		return CTFState{}, errors.New("flag lab details exceed the allowed length")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, flag := range m.state.Flags {
		if flag.Value == value {
			return CTFState{}, errors.New("that flag is already saved")
		}
	}
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return CTFState{}, err
	}
	if title == "" {
		title = fmt.Sprintf("Flag %d", len(m.state.Flags)+1)
	}
	if lab == "" {
		lab = m.state.LabName
	}
	if target == "" {
		target = m.state.Target
	}
	m.state.Flags = append(m.state.Flags, CTFFlag{ID: hex.EncodeToString(id[:]), Title: title, Value: value, Notes: notes, Lab: lab, Target: target, Found: time.Now().UTC()})
	if err := m.saveLocked(); err != nil {
		return CTFState{}, err
	}
	return m.snapshotLocked(), nil
}

func (m *CTFManager) deleteFlag(id string) (CTFState, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, flag := range m.state.Flags {
		if flag.ID == id {
			m.state.Flags = append(m.state.Flags[:i], m.state.Flags[i+1:]...)
			if err := m.saveLocked(); err != nil {
				return CTFState{}, false, err
			}
			return m.snapshotLocked(), true, nil
		}
	}
	return m.snapshotLocked(), false, nil
}

var ctfHostnameRE = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9-]{0,61}[a-z0-9](?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,}$`)

func validCTFTarget(target string) bool {
	if ip, err := netip.ParseAddr(target); err == nil && ip.IsValid() {
		return true
	}
	if prefix, err := netip.ParsePrefix(target); err == nil && prefix.IsValid() {
		return true
	}
	if strings.Contains(target, "://") || strings.ContainsAny(target, "/\\@ \t\r\n") || net.ParseIP(target) != nil {
		return false
	}
	return len(target) <= 253 && ctfHostnameRE.MatchString(target)
}

func safeCTFMessage(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' {
			return -1
		}
		return r
	}, s))
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func sanitizeOVPN(raw string) (string, error) {
	if len(raw) == 0 || len(raw) > ctfProfileLimit {
		return "", errors.New("OpenVPN profile must be between 1 byte and 1 MiB")
	}
	if strings.IndexByte(raw, 0) >= 0 {
		return "", errors.New("OpenVPN profile contains a NUL byte")
	}
	scanner := bufio.NewScanner(strings.NewReader(strings.ReplaceAll(raw, "\r\n", "\n")))
	scanner.Buffer(make([]byte, 4096), 128*1024)
	var out strings.Builder
	var block string
	var hasClient, hasRemote, hasCA bool
	for lineNo := 1; scanner.Scan(); lineNo++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if block != "" {
			if line == "</"+block+">" {
				out.WriteString("</" + block + ">\n")
				if block == "ca" {
					hasCA = true
				}
				block = ""
				continue
			}
			if !regexp.MustCompile(`^[A-Za-z0-9+/= \t-]+$`).MatchString(line) {
				return "", fmt.Errorf("profile line %d: invalid data in inline key block", lineNo)
			}
			out.WriteString(line + "\n")
			continue
		}
		if strings.HasPrefix(line, "<") {
			if !regexp.MustCompile(`^<(ca|cert|key|tls-auth|tls-crypt|tls-crypt-v2)>$`).MatchString(line) {
				return "", fmt.Errorf("profile line %d: unsupported inline block", lineNo)
			}
			block = strings.Trim(line, "<>")
			out.WriteString(line + "\n")
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		key := strings.ToLower(fields[0])
		args := fields[1:]
		if strings.ContainsAny(line, "'`\\") {
			return "", fmt.Errorf("profile line %d: quoted or escaped options are not supported", lineNo)
		}
		if strings.Contains(line, "\"") {
			// OpenVPN profiles commonly quote OpenSSL cipher strings containing
			// punctuation such as @SECLEVEL=0. Accept only one complete quoted
			// argument for tls-cipher, then store its normalized unquoted form.
			if key != "tls-cipher" || len(args) != 1 || len(args[0]) < 2 || args[0][0] != '"' || args[0][len(args[0])-1] != '"' {
				return "", fmt.Errorf("profile line %d: quoted or escaped options are not supported", lineNo)
			}
			args[0] = args[0][1 : len(args[0])-1]
			if args[0] == "" || strings.ContainsAny(args[0], "\"'`\\ \t") {
				return "", fmt.Errorf("profile line %d: invalid quoted TLS cipher", lineNo)
			}
			line = key + " " + args[0]
		}
		ok := false
		switch key {
		case "client":
			ok = len(args) == 0
			hasClient = hasClient || ok
		case "dev":
			ok = len(args) == 1 && strings.EqualFold(args[0], "tun")
		case "proto":
			ok = len(args) == 1 && oneOf(strings.ToLower(args[0]), "udp", "udp4", "udp6", "tcp", "tcp4", "tcp6", "tcp-client", "tcp4-client", "tcp6-client")
		case "remote":
			ok = len(args) >= 2 && len(args) <= 4 && validVPNRemote(args)
			hasRemote = hasRemote || ok
		case "resolv-retry":
			ok = len(args) == 1 && (args[0] == "infinite" || positiveNumber(args[0]))
		case "nobind", "persist-key", "persist-tun", "auth-nocache", "remote-random", "remote-random-hostname", "mute-replay-warnings":
			ok = len(args) == 0
		case "remote-cert-tls":
			ok = len(args) == 1 && args[0] == "server"
		case "key-direction":
			ok = len(args) == 1 && oneOf(args[0], "0", "1")
		case "auth", "cipher", "data-ciphers", "data-ciphers-fallback":
			ok = len(args) == 1 && regexp.MustCompile(`^[A-Za-z0-9_,:+-]+$`).MatchString(args[0])
		case "verb":
			ok = len(args) == 1 && boundedNumber(args[0], 0, 6)
		case "explicit-exit-notify", "ping", "ping-restart", "ping-exit", "reneg-sec", "connect-timeout", "tun-mtu", "mssfix":
			ok = len(args) == 1 && positiveNumber(args[0])
		case "comp-lzo":
			ok = len(args) == 0 || (len(args) == 1 && oneOf(strings.ToLower(args[0]), "yes", "no", "adaptive"))
		case "connect-retry":
			ok = (len(args) == 1 || len(args) == 2) && allPositive(args)
		case "tls-version-min":
			ok = len(args) == 1 && oneOf(args[0], "1.0", "1.1", "1.2", "1.3")
		case "tls-cipher":
			ok = len(args) == 1 && regexp.MustCompile(`^[A-Za-z0-9_:.!+@=,-]+$`).MatchString(args[0])
		case "tls-ciphersuites":
			ok = len(args) == 1 && regexp.MustCompile(`^[A-Za-z0-9_:.!+-]+$`).MatchString(args[0])
		}
		if !ok {
			return "", fmt.Errorf("profile line %d: unsupported or unsafe OpenVPN option %q", lineNo, key)
		}
		out.WriteString(line + "\n")
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if block != "" {
		return "", fmt.Errorf("profile has an unterminated <%s> block", block)
	}
	if !hasClient || !hasRemote || !hasCA {
		return "", errors.New("profile needs client mode, a remote server, and an inline <ca> certificate")
	}
	return out.String(), nil
}

func oneOf(v string, options ...string) bool {
	for _, option := range options {
		if v == option {
			return true
		}
	}
	return false
}

func positiveNumber(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n > 0 && n <= 86400
}

func boundedNumber(v string, min, max int) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n >= min && n <= max
}

func allPositive(values []string) bool {
	for _, value := range values {
		if !positiveNumber(value) {
			return false
		}
	}
	return true
}

func validVPNRemote(args []string) bool {
	host := strings.Trim(args[0], "[]")
	if !validCTFTarget(host) || !boundedNumber(args[1], 1, 65535) {
		return false
	}
	if len(args) >= 3 && !oneOf(strings.ToLower(args[2]), "udp", "udp4", "udp6", "tcp", "tcp4", "tcp6", "tcp-client", "tcp4-client", "tcp6-client") {
		return false
	}
	return len(args) < 4 || (len(args) == 4 && args[3] == "1")
}

type ctfLabRequest struct {
	Name   string `json:"name"`
	Target string `json:"target"`
	Notes  string `json:"notes"`
}

type ctfFlagRequest struct {
	Title  string `json:"title"`
	Value  string `json:"value"`
	Notes  string `json:"notes"`
	Lab    string `json:"lab_name"`
	Target string `json:"target"`
}

func (s *Server) ctfGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.ctf.snapshot())
}

func (s *Server) ctfUploadProfile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, ctfProfileLimit+64*1024)
	if err := r.ParseMultipartForm(ctfProfileLimit); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid or oversized profile upload")
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("profile")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "choose an OpenVPN .ovpn profile")
		return
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, ctfProfileLimit+1))
	if err != nil || len(content) > ctfProfileLimit {
		writeErr(w, http.StatusRequestEntityTooLarge, "OpenVPN profile exceeds the 1 MiB limit")
		return
	}
	state, err := s.ctf.uploadProfile(header.Filename, content)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) ctfConnect(w http.ResponseWriter, _ *http.Request) {
	state, err := s.ctf.connect()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) ctfDisconnect(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.ctf.disconnect())
}

func (s *Server) ctfUpdateLab(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2*ctfTextLimit)
	var req ctfLabRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid lab details")
		return
	}
	state, err := s.ctf.updateLab(req.Name, req.Target, req.Notes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, state)
}

type ctfStealthRequest struct {
	Stealth bool `json:"stealth"`
}

func (s *Server) ctfSetStealth(w http.ResponseWriter, r *http.Request) {
	var req ctfStealthRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	state, err := s.ctf.setStealth(req.Stealth)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) ctfAddFlag(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 3*ctfTextLimit)
	var req ctfFlagRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid flag details")
		return
	}
	state, err := s.ctf.addFlag(req.Title, req.Value, req.Notes, req.Lab, req.Target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, state)
}

func (s *Server) ctfDeleteFlag(w http.ResponseWriter, r *http.Request) {
	state, deleted, err := s.ctf.deleteFlag(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not update saved flags")
		return
	}
	if !deleted {
		writeErr(w, http.StatusNotFound, "saved flag not found")
		return
	}
	writeJSON(w, http.StatusOK, state)
}
