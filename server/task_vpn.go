package server

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxTaskVPNTunnels caps concurrent tunnels across all tasks; maxTunnelsPerTask
// caps them within one task. A task may hold more than one tunnel at a time (for
// example an audit-network tunnel and a separate OT-network tunnel in a segmented
// CTF), each on its own routed subnet in PHALANX's privileged network namespace.
const maxTaskVPNTunnels = 4
const maxTunnelsPerTask = 3

type TaskVPNState struct {
	TaskID      int64      `json:"task_id"`
	ProfilePath string     `json:"profile_path,omitempty"`
	Status      string     `json:"status"`
	Message     string     `json:"message,omitempty"`
	Interface   string     `json:"interface,omitempty"`
	Address     string     `json:"address,omitempty"`
	Routes      []string   `json:"routes,omitempty"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
}

type taskVPNTunnel struct {
	taskID     int64
	profile    string
	key        string
	state      TaskVPNState
	cmd        *exec.Cmd
	configPath string
	ready      chan struct{}
	done       chan struct{}
	readyOnce  sync.Once
	doneOnce   sync.Once
}

// TaskVPNManager runs task-owned OpenVPN profiles in PHALANX's privileged network
// namespace. Agents request tunnels through this manager; their shell processes
// never receive CAP_NET_ADMIN. Tunnels are keyed by (task, profile) so a single
// task can hold several at once, each adding only its own routes.
type TaskVPNManager struct {
	mu         sync.Mutex
	dataDir    string
	profileDir string
	ctx        context.Context
	tunnels    map[string]*taskVPNTunnel
}

// tunKey identifies a tunnel by task and canonical profile path. The NUL separator
// cannot appear in a cleaned relative path, so keys never collide.
func tunKey(taskID int64, profile string) string {
	return strconv.FormatInt(taskID, 10) + "\x00" + profile
}

// canonProfilePath normalizes a profile path the same way readTaskProfile does, so
// status/disconnect look up the key that connect stored without re-reading the file.
func canonProfilePath(relPath string) string {
	return filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
}

func newTaskVPNManager(dataDir, keyDir string, ctx context.Context) *TaskVPNManager {
	profileDir := filepath.Join(keyDir, "ctf", "task-tunnels")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return &TaskVPNManager{dataDir: dataDir, profileDir: profileDir, ctx: ctx, tunnels: map[string]*taskVPNTunnel{}}
	}
	_ = os.Chmod(profileDir, 0o700)
	// These are sanitized private-key-bearing copies left by a prior process. The
	// OpenVPN children receive a parent-death signal, so no prior process can still
	// be using them after PHALANX starts again.
	if entries, err := os.ReadDir(profileDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".ovpn") {
				_ = os.Remove(filepath.Join(profileDir, entry.Name()))
			}
		}
	}
	m := &TaskVPNManager{dataDir: dataDir, profileDir: profileDir, ctx: ctx, tunnels: map[string]*taskVPNTunnel{}}
	if ctx != nil {
		go func() {
			<-ctx.Done()
			m.disconnectAll()
		}()
	}
	return m
}

// Manage returns a single TaskVPNState for connect and for status/disconnect that
// name a profile_path; for status/disconnect without a profile_path it returns a
// []TaskVPNState covering every tunnel the task currently holds.
func (m *TaskVPNManager) Manage(ctx context.Context, taskID int64, action, profilePath string) (any, error) {
	if m == nil {
		return TaskVPNState{}, errors.New("task VPN manager is unavailable")
	}
	if taskID <= 0 {
		return TaskVPNState{}, errors.New("a current task is required")
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "connect":
		return m.connect(ctx, taskID, profilePath)
	case "status":
		return m.status(taskID, profilePath), nil
	case "disconnect":
		return m.disconnect(taskID, profilePath), nil
	default:
		return TaskVPNState{}, errors.New("action must be connect, status, or disconnect")
	}
}

// status with a profile returns that one tunnel; without a profile it returns all
// of the task's tunnels (an empty slice when it holds none).
func (m *TaskVPNManager) status(taskID int64, relPath string) any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(relPath) != "" {
		if t := m.tunnels[tunKey(taskID, canonProfilePath(relPath))]; t != nil {
			return cloneTaskVPNState(t.state)
		}
		return TaskVPNState{TaskID: taskID, ProfilePath: canonProfilePath(relPath), Status: "disconnected"}
	}
	return m.listLocked(taskID)
}

func (m *TaskVPNManager) listLocked(taskID int64) []TaskVPNState {
	out := []TaskVPNState{}
	for _, t := range m.tunnels {
		if t.taskID == taskID {
			out = append(out, cloneTaskVPNState(t.state))
		}
	}
	return out
}

func cloneTaskVPNState(in TaskVPNState) TaskVPNState {
	in.Routes = append([]string(nil), in.Routes...)
	return in
}

func (m *TaskVPNManager) connect(ctx context.Context, taskID int64, relPath string) (TaskVPNState, error) {
	if _, err := exec.LookPath("openvpn"); err != nil {
		return TaskVPNState{}, errors.New("OpenVPN is not installed in the PHALANX runtime")
	}
	if _, err := os.Stat("/dev/net/tun"); err != nil {
		return TaskVPNState{}, errors.New("TUN is unavailable; enable the PHALANX CTF Docker Compose overlay and host TUN device")
	}
	profile, content, err := m.readTaskProfile(taskID, relPath)
	if err != nil {
		return TaskVPNState{}, err
	}
	sanitized, err := sanitizeOVPN(string(content))
	if err != nil {
		return TaskVPNState{}, err
	}

	key := tunKey(taskID, profile)
	m.mu.Lock()
	// Reconnecting the same profile is idempotent: hand back the live tunnel.
	if old := m.tunnels[key]; old != nil && (old.state.Status == "connecting" || old.state.Status == "connected" || old.state.Status == "stopping") {
		state := cloneTaskVPNState(old.state)
		m.mu.Unlock()
		return state, nil
	}
	globalActive, taskActive := 0, 0
	for _, current := range m.tunnels {
		if current.state.Status == "connecting" || current.state.Status == "connected" || current.state.Status == "stopping" {
			globalActive++
			if current.taskID == taskID {
				taskActive++
			}
		}
	}
	if taskActive >= maxTunnelsPerTask {
		m.mu.Unlock()
		return TaskVPNState{}, fmt.Errorf("this task already holds %d OpenVPN tunnels (the per-task limit); disconnect one before adding another", maxTunnelsPerTask)
	}
	if globalActive >= maxTaskVPNTunnels {
		m.mu.Unlock()
		return TaskVPNState{}, fmt.Errorf("the task VPN limit of %d concurrent tunnels is reached", maxTaskVPNTunnels)
	}
	if err := os.MkdirAll(m.profileDir, 0o700); err != nil {
		m.mu.Unlock()
		return TaskVPNState{}, errors.New("could not prepare private task VPN storage")
	}
	configPath := m.configPathFor(taskID, profile)
	if err := os.WriteFile(configPath, []byte(sanitized), 0o600); err != nil {
		m.mu.Unlock()
		return TaskVPNState{}, errors.New("could not store the sanitized OpenVPN profile")
	}
	_ = os.Chmod(configPath, 0o600)
	cmd := exec.Command("openvpn", "--config", configPath, "--verb", "3", "--pull-filter", "ignore", "redirect-gateway")
	setOpenVPNParentDeath(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = os.Remove(configPath)
		m.mu.Unlock()
		return TaskVPNState{}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.Remove(configPath)
		m.mu.Unlock()
		return TaskVPNState{}, err
	}
	t := &taskVPNTunnel{
		taskID:     taskID,
		profile:    profile,
		key:        key,
		state:      TaskVPNState{TaskID: taskID, ProfilePath: profile, Status: "connecting", Message: "Starting the task OpenVPN tunnel"},
		cmd:        cmd,
		configPath: configPath,
		ready:      make(chan struct{}),
		done:       make(chan struct{}),
	}
	if err := cmd.Start(); err != nil {
		_ = os.Remove(configPath)
		m.mu.Unlock()
		return TaskVPNState{}, errors.New("OpenVPN could not start")
	}
	m.tunnels[key] = t
	m.mu.Unlock()
	go m.watch(t, stdout, stderr)

	timer := time.NewTimer(25 * time.Second)
	defer timer.Stop()
	select {
	case <-t.ready:
	case <-timer.C:
	case <-ctx.Done():
	}
	s := m.status(taskID, profile)
	if st, ok := s.(TaskVPNState); ok {
		return st, nil
	}
	return TaskVPNState{TaskID: taskID, ProfilePath: profile, Status: "disconnected"}, nil
}

// configPathFor gives each (task, profile) its own on-disk config so two tunnels in
// one task never overwrite each other's sanitized file.
func (m *TaskVPNManager) configPathFor(taskID int64, profile string) string {
	sum := sha1.Sum([]byte(profile))
	return filepath.Join(m.profileDir, fmt.Sprintf("task-%d-%s.ovpn", taskID, hex.EncodeToString(sum[:6])))
}

func (m *TaskVPNManager) readTaskProfile(taskID int64, relPath string) (string, []byte, error) {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" || filepath.IsAbs(relPath) || strings.Contains(relPath, "\\") {
		return "", nil, errors.New("profile_path must be a relative path inside the current task directory")
	}
	for _, part := range strings.Split(filepath.ToSlash(relPath), "/") {
		if part == ".." {
			return "", nil, errors.New("profile_path cannot leave the current task directory")
		}
	}
	clean := filepath.Clean(filepath.FromSlash(relPath))
	if clean == "." || !strings.EqualFold(filepath.Ext(clean), ".ovpn") {
		return "", nil, errors.New("profile_path must name an .ovpn file in the current task directory")
	}
	root := filepath.Join(m.dataDir, "tasks", strconv.FormatInt(taskID, 10))
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", nil, errors.New("current task data directory is unavailable")
	}
	path := filepath.Join(root, clean)
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, errors.New("OpenVPN profile was not found inside the current task directory")
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil, errors.New("profile_path resolves outside the current task directory")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() > ctfProfileLimit {
		return "", nil, errors.New("OpenVPN profile must be a regular file no larger than 1 MiB")
	}
	content, err := os.ReadFile(resolved)
	if err != nil {
		return "", nil, errors.New("could not read OpenVPN profile")
	}
	return filepath.ToSlash(filepath.Clean(relPath)), content, nil
}

func (m *TaskVPNManager) watch(t *taskVPNTunnel, stdout, stderr io.Reader) {
	var readers sync.WaitGroup
	readers.Add(2)
	for _, stream := range []io.Reader{stdout, stderr} {
		go func(r io.Reader) {
			defer readers.Done()
			scanner := bufio.NewScanner(r)
			scanner.Buffer(make([]byte, 4096), 64*1024)
			for scanner.Scan() {
				m.consumeLine(t, scanner.Text())
			}
		}(stream)
	}
	readers.Wait()
	err := t.cmd.Wait()
	m.mu.Lock()
	if m.tunnels[t.key] == t {
		if t.state.Status == "stopping" {
			t.state.Status = "disconnected"
			t.state.Message = "Task OpenVPN tunnel disconnected"
		} else if t.state.Status != "error" {
			t.state.Status = "error"
			t.state.Message = "OpenVPN exited unexpectedly"
			if err != nil {
				t.state.Message = "OpenVPN exited: " + safeCTFMessage(err.Error())
			}
		}
		t.cmd = nil
		t.readyOnce.Do(func() { close(t.ready) })
		t.doneOnce.Do(func() { close(t.done) })
	}
	m.mu.Unlock()
	_ = os.Remove(t.configPath)
}

var taskVPNRouteRE = regexp.MustCompile(`(^|[, '])route ([0-9.]+) ([0-9.]+)`)

func (m *TaskVPNManager) consumeLine(t *taskVPNTunnel, line string) {
	line = safeCTFMessage(strings.TrimSpace(line))
	if line == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tunnels[t.key] != t {
		return
	}
	if strings.Contains(line, "TUN/TAP device ") {
		fields := strings.Fields(line)
		for i, field := range fields {
			if field == "device" && i+1 < len(fields) {
				t.state.Interface = strings.TrimSuffix(fields[i+1], " opened")
			}
		}
	}
	if strings.Contains(line, "net_addr_v4_add: ") {
		fields := strings.Fields(line)
		for i, field := range fields {
			if field == "net_addr_v4_add:" && i+1 < len(fields) {
				t.state.Address = fields[i+1]
			}
		}
	}
	for _, match := range taskVPNRouteRE.FindAllStringSubmatch(line, -1) {
		ip := net.ParseIP(match[2]).To4()
		maskIP := net.ParseIP(match[3]).To4()
		if ip == nil || maskIP == nil {
			continue
		}
		bits, _ := net.IPMask(maskIP).Size()
		prefix := fmt.Sprintf("%s/%d", ip.String(), bits)
		found := false
		for _, route := range t.state.Routes {
			if route == prefix {
				found = true
				break
			}
		}
		if !found {
			t.state.Routes = append(t.state.Routes, prefix)
		}
	}
	if strings.Contains(line, "Initialization Sequence Completed") {
		t.state.Status = "connected"
		t.state.Message = "Task OpenVPN tunnel is connected"
		now := time.Now().UTC()
		t.state.ConnectedAt = &now
		t.readyOnce.Do(func() { close(t.ready) })
		return
	}
	lower := strings.ToLower(line)
	if strings.Contains(lower, "options error") || strings.Contains(lower, "cannot open tun/tap") || strings.Contains(lower, "exiting due to fatal error") {
		t.state.Status = "error"
		t.state.Message = line
		t.readyOnce.Do(func() { close(t.ready) })
		_ = t.cmd.Process.Signal(os.Interrupt)
	}
}

// disconnect with a profile stops that one tunnel; without a profile it stops every
// tunnel the task holds and returns their final states.
func (m *TaskVPNManager) disconnect(taskID int64, relPath string) any {
	if strings.TrimSpace(relPath) != "" {
		return m.disconnectOne(taskID, canonProfilePath(relPath))
	}
	m.mu.Lock()
	profiles := make([]string, 0, len(m.tunnels))
	for _, t := range m.tunnels {
		if t.taskID == taskID {
			profiles = append(profiles, t.profile)
		}
	}
	m.mu.Unlock()
	out := []TaskVPNState{}
	for _, p := range profiles {
		out = append(out, m.disconnectOne(taskID, p))
	}
	return out
}

func (m *TaskVPNManager) disconnectOne(taskID int64, profile string) TaskVPNState {
	key := tunKey(taskID, profile)
	m.mu.Lock()
	t := m.tunnels[key]
	if t == nil {
		m.mu.Unlock()
		return TaskVPNState{TaskID: taskID, ProfilePath: profile, Status: "disconnected"}
	}
	cmd := t.cmd
	if cmd == nil || cmd.Process == nil {
		state := cloneTaskVPNState(t.state)
		delete(m.tunnels, key)
		m.mu.Unlock()
		_ = os.Remove(t.configPath)
		return state
	}
	t.state.Status = "stopping"
	t.state.Message = "Stopping task OpenVPN tunnel"
	m.mu.Unlock()
	_ = cmd.Process.Signal(os.Interrupt)
	select {
	case <-t.done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-t.done
	}
	m.mu.Lock()
	state := cloneTaskVPNState(t.state)
	delete(m.tunnels, key)
	m.mu.Unlock()
	_ = os.Remove(t.configPath)
	return state
}

func (m *TaskVPNManager) disconnectAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	type ref struct {
		taskID  int64
		profile string
	}
	refs := make([]ref, 0, len(m.tunnels))
	for _, t := range m.tunnels {
		refs = append(refs, ref{t.taskID, t.profile})
	}
	m.mu.Unlock()
	for _, r := range refs {
		m.disconnectOne(r.taskID, r.profile)
	}
}
