package client

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	pidFileName      = "client.pid"
	logFileName      = "client.log"
	stopPollInterval = 50 * time.Millisecond
	stopWaitLimit    = 5 * time.Second
	startVerifyDelay = 200 * time.Millisecond
)

var (
	ErrAlreadyRunning = errors.New("client daemon is already running")
	ErrNotRunning     = errors.New("client daemon is not running")
)

type DaemonManager struct {
	runtimeDir string
}

func NewDaemonManager(runtimeDir string) (*DaemonManager, error) {
	if runtimeDir == "" {
		dir, err := DefaultRuntimeDir()
		if err != nil {
			return nil, err
		}

		runtimeDir = dir
	}

	return &DaemonManager{runtimeDir: runtimeDir}, nil
}

func DefaultRuntimeDir() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		return filepath.Join(xdg, "penguin-bot"), nil
	}

	return filepath.Join(os.TempDir(), fmt.Sprintf("penguin-bot-%d", os.Getuid())), nil
}

func (m *DaemonManager) RuntimeDir() string {
	return m.runtimeDir
}

func (m *DaemonManager) LogPath() string {
	return filepath.Join(m.runtimeDir, logFileName)
}

func (m *DaemonManager) PIDPath() string {
	return filepath.Join(m.runtimeDir, pidFileName)
}

func (m *DaemonManager) Start(configPath string) (int, error) {
	if _, err := LoadConfig(configPath); err != nil {
		return 0, fmt.Errorf("load config before start: %w", err)
	}

	running, pid, err := m.Status()
	if err != nil {
		return 0, err
	}

	if running {
		return pid, ErrAlreadyRunning
	}

	if mkErr := os.MkdirAll(m.runtimeDir, 0o700); mkErr != nil {
		return 0, fmt.Errorf("create runtime dir: %w", mkErr)
	}

	exePath, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("resolve executable path: %w", err)
	}

	root, err := os.OpenRoot(m.runtimeDir)
	if err != nil {
		return 0, fmt.Errorf("open runtime dir: %w", err)
	}

	defer func() {
		_ = root.Close()
	}()

	logFile, err := root.OpenFile(logFileName, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, fmt.Errorf("open daemon log: %w", err)
	}

	defer func() {
		_ = logFile.Close()
	}()

	devNull, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if err != nil {
		return 0, fmt.Errorf("open devnull: %w", err)
	}

	defer func() {
		_ = devNull.Close()
	}()

	cmd := exec.Command(exePath, "run", "--config", configPath, "--runtime-dir", m.runtimeDir)
	cmd.Stdin = devNull
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("start background client: %w", err)
	}

	childPID := cmd.Process.Pid
	if err := m.WritePID(childPID); err != nil {
		_ = syscall.Kill(childPID, syscall.SIGTERM)

		return 0, err
	}

	if err := cmd.Process.Release(); err != nil {
		return 0, fmt.Errorf("release daemon process: %w", err)
	}

	time.Sleep(startVerifyDelay)

	if !processAlive(childPID) {
		_ = m.RemovePID(childPID)

		return 0, fmt.Errorf("client exited immediately after start, see %s", m.LogPath())
	}

	return childPID, nil
}

func (m *DaemonManager) Stop() (int, error) {
	running, pid, err := m.Status()
	if err != nil {
		return 0, err
	}

	if !running {
		_ = m.removePIDUnchecked()

		return 0, ErrNotRunning
	}

	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			_ = m.removePIDUnchecked()

			return 0, ErrNotRunning
		}

		return 0, fmt.Errorf("send SIGTERM to pid %d: %w", pid, err)
	}

	deadline := time.Now().Add(stopWaitLimit)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			_ = m.RemovePID(pid)

			return pid, nil
		}

		time.Sleep(stopPollInterval)
	}

	return pid, fmt.Errorf("process %d did not exit within %s", pid, stopWaitLimit)
}

func (m *DaemonManager) Status() (bool, int, error) {
	pid, err := m.readPID()
	if errors.Is(err, os.ErrNotExist) {
		return false, 0, nil
	}

	if err != nil {
		return false, 0, err
	}

	if !processAlive(pid) {
		_ = m.removePIDUnchecked()

		return false, 0, nil
	}

	return true, pid, nil
}

func (m *DaemonManager) WritePID(pid int) error {
	if err := os.MkdirAll(m.runtimeDir, 0o700); err != nil {
		return fmt.Errorf("create runtime dir: %w", err)
	}

	root, err := os.OpenRoot(m.runtimeDir)
	if err != nil {
		return fmt.Errorf("open runtime dir: %w", err)
	}

	defer func() {
		_ = root.Close()
	}()

	f, err := root.OpenFile(pidFileName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open pid file: %w", err)
	}

	if _, err := f.WriteString(strconv.Itoa(pid) + "\n"); err != nil {
		_ = f.Close()

		return fmt.Errorf("write pid file: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("close pid file: %w", err)
	}

	return nil
}

func (m *DaemonManager) RemovePID(expectedPID int) error {
	pid, err := m.readPID()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	if pid != expectedPID {
		return nil
	}

	return m.removePIDUnchecked()
}

func (m *DaemonManager) readPID() (int, error) {
	root, err := os.OpenRoot(m.runtimeDir)
	if err != nil {
		return 0, err
	}

	defer func() {
		_ = root.Close()
	}()

	data, err := root.ReadFile(pidFileName)
	if err != nil {
		return 0, err
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid pid file content: %q", strings.TrimSpace(string(data)))
	}

	return pid, nil
}

func (m *DaemonManager) removePIDUnchecked() error {
	root, err := os.OpenRoot(m.runtimeDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return err
	}

	defer func() {
		_ = root.Close()
	}()

	err = root.Remove(pidFileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	return err
}

func processAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}

	procRoot, err := os.OpenRoot("/proc")
	if err != nil {
		return true
	}

	defer func() {
		_ = procRoot.Close()
	}()

	statBytes, err := procRoot.ReadFile(filepath.Join(strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}

	stat := string(statBytes)
	idx := strings.LastIndexByte(stat, ')')

	if idx == -1 || idx+2 >= len(stat) {
		return true
	}

	return stat[idx+2] != 'Z'
}
