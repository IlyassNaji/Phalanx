package server

import (
	"bufio"
	"context"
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

const maxTaskVPNTunnels = 4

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
	state      TaskVPNState
	cmd        *exec.Cmd
	configPath string
	ready      chan struct{}
	done       chan struct{}
	readyOnce  sync.Once
	doneOnce   sync.Once
}

// TaskVPNManager runs task-owned OpenVPN profiles in PHALANX's privileged network
// namespace. Agents request a tunnel through this manager; their shell processes
// never receive CAP_NET_ADMIN.
type TaskVPNManager struct {
	mu         sync.Mutex
	dataDir    string
	profileDir string
	ctx        context.Context
	tunnels    map[int64]*taskVPNTunnel
}

func newTaskVPNManager(dataDir, keyDir string, ctx context.Context) *TaskVPNManager {
	profileDir := filepath.Join(keyDir, "ctf", "task-tunnels")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return &TaskVPNManager{dataDir: dataDir, profileDir: profileDir, ctx: ctx, tunnels: map[int64]*taskVPNTunnel{}}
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
	m := &TaskVPNManager{dataDir: dataDir, profileDir: profileDir, ctx: ctx, tunnels: map[int64]*taskVPNTunnel{}}
	if ctx != nil {
		go func() {
			<-ctx.Done()
			m.disconnectAll()
		}()
	}
	return m
}

func (m *TaskVPNManager) Manage(ctx context.Context, taskID int64, action, profilePath string) (TaskVPNState, error) {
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
		return m.status(taskID), nil
	case "disconnect":
		return m.disconnect(taskID), nil
	default:
		return TaskVPNState{}, errors.New("action must be connect, status, or disconnect")
	}
}

func (m *TaskVPNManager) status(taskID int64) TaskVPNState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.tunnels[taskID]; t != nil {
		return cloneTaskVPNState(t.state)
	}
	return TaskVPNState{TaskID: taskID, Status: "disconnected"}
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

	m.mu.Lock()
	if old := m.tunnels[taskID]; old != nil && (old.state.Status == "connecting" || old.state.Status == "connected" || old.state.Status == "stopping") {
		state := cloneTaskVPNState(old.state)
		if old.state.ProfilePath == profile {
			m.mu.Unlock()
			return state, nil
		}
		m.mu.Unlock()
		return TaskVPNState{}, errors.New("this task already has an active OpenVPN tunnel; disconnect it before switching profiles")
	}
	active := 0
	for _, current := range m.tunnels {
		if current.state.Status == "connecting" || current.state.Status == "connected" || current.state.Status == "stopping" {
			active++
		}
	}
	if active >= maxTaskVPNTunnels {
		m.mu.Unlock()
		return TaskVPNState{}, fmt.Errorf("the task VPN limit of %d concurrent tunnels is reached", maxTaskVPNTunnels)
	}
	if err := os.MkdirAll(m.profileDir, 0o700); err != nil {
		m.mu.Unlock()
		return TaskVPNState{}, errors.New("could not prepare private task VPN storage")
	}
	configPath := filepath.Join(m.profileDir, fmt.Sprintf("task-%d.ovpn", taskID))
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
	m.tunnels[taskID] = t
	m.mu.Unlock()
	go m.watch(taskID, t, stdout, stderr)

	timer := time.NewTimer(25 * time.Second)
	defer timer.Stop()
	select {
	case <-t.ready:
	case <-timer.C:
	case <-ctx.Done():
	}
	return m.status(taskID), nil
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

func (m *TaskVPNManager) watch(taskID int64, t *taskVPNTunnel, stdout, stderr io.Reader) {
	var readers sync.WaitGroup
	readers.Add(2)
	for _, stream := range []io.Reader{stdout, stderr} {
		go func(r io.Reader) {
			defer readers.Done()
			scanner := bufio.NewScanner(r)
			scanner.Buffer(make([]byte, 4096), 64*1024)
			for scanner.Scan() {
				m.consumeLine(taskID, t, scanner.Text())
			}
		}(stream)
	}
	readers.Wait()
	err := t.cmd.Wait()
	m.mu.Lock()
	if m.tunnels[taskID] == t {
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

func (m *TaskVPNManager) consumeLine(taskID int64, t *taskVPNTunnel, line string) {
	line = safeCTFMessage(strings.TrimSpace(line))
	if line == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tunnels[taskID] != t {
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

func (m *TaskVPNManager) disconnect(taskID int64) TaskVPNState {
	m.mu.Lock()
	t := m.tunnels[taskID]
	if t == nil {
		m.mu.Unlock()
		return TaskVPNState{TaskID: taskID, Status: "disconnected"}
	}
	cmd := t.cmd
	if cmd == nil || cmd.Process == nil {
		state := cloneTaskVPNState(t.state)
		delete(m.tunnels, taskID)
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
	delete(m.tunnels, taskID)
	m.mu.Unlock()
	_ = os.Remove(t.configPath)
	return state
}

func (m *TaskVPNManager) disconnectAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	ids := make([]int64, 0, len(m.tunnels))
	for id := range m.tunnels {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.disconnect(id)
	}
}
