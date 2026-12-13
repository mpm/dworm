package host

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mpm/dworm/internal/host/endpointbundle"
	"github.com/mpm/dworm/internal/protocol"
)

// EndpointManager handles communication with the endpoint inside the container
type EndpointManager struct {
	containerID  string
	endpointPath string
	mux          *protocol.Mux
	cmd          *exec.Cmd
	logger       *log.Logger
	stderrWriter io.Writer
	setupTimeout time.Duration
}

// NewEndpointManager creates a new endpoint manager.
// If logWriter is non-nil, it is used for both the host logger and endpoint stderr.
// Otherwise, logs go to os.Stderr (via CRWriter when it is a terminal).
func NewEndpointManager(containerID string, logWriter io.Writer) *EndpointManager {
	stderr := protocol.NewLogWriter(os.Stderr)
	if logWriter != nil {
		stderr = logWriter
	}
	return &EndpointManager{
		containerID:  containerID,
		logger:       log.New(stderr, "[host] ", log.LstdFlags),
		stderrWriter: stderr,
		setupTimeout: protocol.TunnelSetupTimeout,
	}
}

// InjectAndStart copies the endpoint binary to the container and starts it
func (e *EndpointManager) InjectAndStart() error {
	// Inspect the immutable image ID used by this container, not a mutable tag
	// or the Docker daemon's own architecture (which may run emulated images).
	image, err := exec.Command("docker", "inspect", "--type", "container", "--format", "{{.Image}}", e.containerID).Output()
	if err != nil {
		return fmt.Errorf("inspect container image: %w", err)
	}
	platform, err := exec.Command("docker", "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", strings.TrimSpace(string(image))).Output()
	if err != nil {
		return fmt.Errorf("inspect container image platform: %w", err)
	}
	payload, err := endpointbundle.Payload(string(platform))
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "dworm-endpoint-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	endpointBinaryPath := filepath.Join(dir, "dworm_endpoint")
	if err := os.WriteFile(endpointBinaryPath, payload, 0700); err != nil {
		return err
	}
	// Copy binary to container
	containerPath := "/tmp/dworm_endpoint"
	// Rename a unique staged file atomically: existing processes keep their inode.
	stage := containerPath + "." + filepath.Base(dir)
	// docker cp keeps the host file's UID/GID, which need not be the
	// container user's (e.g. remote user 1001 with updateRemoteUserUID off,
	// host user 1000). That user may then neither chmod the staged file nor
	// move or remove it in the sticky /tmp. Staging therefore runs as root,
	// and the published binary is root-owned 0755, runnable by every user.
	defer exec.Command("docker", "exec", "-u", "0", e.containerID, "rm", "-f", stage).Run()

	e.logger.Printf("Copying endpoint binary to container...")
	copyCmd := exec.Command("docker", "cp", endpointBinaryPath, fmt.Sprintf("%s:%s", e.containerID, stage))
	if output, err := copyCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to copy endpoint binary: %w\noutput: %s", err, string(output))
	}

	publishCmd := exec.Command("docker", "exec", "-u", "0", e.containerID, "sh", "-c",
		`chown 0:0 "$1" && chmod 0755 "$1" && mv -f "$1" "$2"`, "sh", stage, containerPath)
	if output, err := publishCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to publish endpoint: %w\noutput: %s", err, string(output))
	}
	e.endpointPath = containerPath

	// Start endpoint process as the container's default user (not root):
	// its sockets, agent forwarding and git config belong to that user.
	e.logger.Printf("Starting endpoint process...")
	e.cmd = exec.Command("docker", "exec", "-i", e.containerID, containerPath)

	stdin, err := e.cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("failed to get stdin pipe: %w", err)
	}

	stdout, err := e.cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("failed to get stdout pipe: %w", err)
	}

	// Forward stderr to configured writer
	e.cmd.Stderr = e.stderrWriter

	if err := e.cmd.Start(); err != nil {
		return fmt.Errorf("failed to start endpoint: %w", err)
	}

	// Create multiplexer
	rwc := &pipeReadWriteCloser{
		reader: stdout,
		writer: stdin,
	}

	e.mux, err = protocol.NewClientMux(rwc, e.logger)
	if err != nil {
		e.cmd.Process.Kill()
		return fmt.Errorf("failed to create mux: %w", err)
	}

	e.logger.Printf("Endpoint started successfully")
	return nil
}

// SendInit sends the init message with environment variables and agent forwarding config
func (e *EndpointManager) SendInit(envVars map[string]string, agentForward bool, agentSocketPath string, gpgForward bool, gpgSocketPath string, gitConfigContent string, gitCredForward bool, gpgPublicKeys string) error {
	return e.mux.SendControl(protocol.TypeInit, &protocol.InitMessage{
		EnvVars:          envVars,
		AgentForward:     agentForward,
		AgentSocketPath:  agentSocketPath,
		GPGForward:       gpgForward,
		GPGSocketPath:    gpgSocketPath,
		GitConfigContent: gitConfigContent,
		GitCredForward:   gitCredForward,
		GPGPublicKeys:    gpgPublicKeys,
		ProtocolVersion:  protocol.ProtocolVersion,
	})
}

// GetMux returns the underlying multiplexer for agent handling
func (e *EndpointManager) GetMux() *protocol.Mux {
	return e.mux
}

// Mux returns the bridge multiplexer (endpointConn).
func (e *EndpointManager) Mux() *protocol.Mux {
	return e.mux
}

// RecvControl receives a control message
func (e *EndpointManager) RecvControl() (string, []byte, error) {
	return e.mux.RecvControl()
}

// WaitEnvironmentReady is called before starting the general control reader.
func (e *EndpointManager) WaitEnvironmentReady() error {
	return waitEnvironmentReady(e.mux, 30*time.Second)
}

// waitEnvironmentReady reads the endpoint's answer to init. It closes the mux
// on timeout.
func waitEnvironmentReady(mux *protocol.Mux, timeout time.Duration) error {
	result := make(chan error, 1)
	go func() {
		kind, data, err := mux.RecvControl()
		if err == nil {
			err = checkEnvironmentReady(kind, data)
		}
		result <- err
	}()
	select {
	case err := <-result:
		return err
	case <-time.After(timeout):
		mux.Close()
		return fmt.Errorf("timed out waiting for environment initialization")
	}
}

func checkEnvironmentReady(kind string, data []byte) error {
	switch kind {
	case protocol.TypeEnvironmentReady:
		var ready protocol.EnvironmentReadyMessage
		if len(data) > 0 {
			if err := json.Unmarshal(data, &ready); err != nil {
				return fmt.Errorf("invalid environment acknowledgement: %w", err)
			}
		}
		if ready.ProtocolVersion != protocol.ProtocolVersion {
			return fmt.Errorf("endpoint protocol version %d does not match host protocol version %d", ready.ProtocolVersion, protocol.ProtocolVersion)
		}
		return nil
	case protocol.TypeInitError:
		var initErr protocol.InitErrorMessage
		json.Unmarshal(data, &initErr)
		return fmt.Errorf("endpoint rejected init: %s", initErr.Error)
	default:
		return fmt.Errorf("expected environment acknowledgement, got %s", kind)
	}
}

// OpenTunnelStream opens a new stream for tunneling to a port
func (e *EndpointManager) OpenTunnelStream(port int) (net.Conn, error) {
	return openTunnelStream(e.mux, port, e.setupTimeout)
}

// openTunnelStream opens a tunnel stream to port and waits for the endpoint
// to confirm the connection.
func openTunnelStream(mux *protocol.Mux, port int, setupTimeout time.Duration) (net.Conn, error) {
	stream, err := mux.OpenStream()
	if err != nil {
		return nil, err
	}
	if setupTimeout == 0 {
		setupTimeout = protocol.TunnelSetupTimeout
	}
	if err := stream.SetDeadline(time.Now().Add(setupTimeout)); err != nil {
		stream.Close()
		return nil, fmt.Errorf("failed to set tunnel setup deadline: %w", err)
	}

	// Send stream type and port as 4-byte header
	portBuf := []byte{
		protocol.StreamTypeTunnel,
		byte(port >> 24),
		byte(port >> 16),
		byte(port >> 8),
		byte(port),
	}

	if _, err := stream.Write(portBuf); err != nil {
		stream.Close()
		return nil, fmt.Errorf("failed to send port: %w", err)
	}

	// Read response
	respBuf := make([]byte, 1)
	if _, err := io.ReadFull(stream, respBuf); err != nil {
		stream.Close()
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if respBuf[0] != 1 {
		stream.Close()
		return nil, fmt.Errorf("tunnel connection failed")
	}
	if err := stream.SetDeadline(time.Time{}); err != nil {
		stream.Close()
		return nil, fmt.Errorf("failed to clear tunnel setup deadline: %w", err)
	}

	return stream, nil
}

// Close shuts down the endpoint connection
func (e *EndpointManager) Close() error {
	if e.mux != nil {
		e.mux.Close()
	}
	if e.cmd != nil && e.cmd.Process != nil {
		e.cmd.Process.Kill()
		e.cmd.Wait()
	}
	return nil
}

// pipeReadWriteCloser wraps pipes as a ReadWriteCloser
type pipeReadWriteCloser struct {
	reader io.ReadCloser
	writer io.WriteCloser
}

func (p *pipeReadWriteCloser) Read(b []byte) (int, error) {
	return p.reader.Read(b)
}

func (p *pipeReadWriteCloser) Write(b []byte) (int, error) {
	return p.writer.Write(b)
}

func (p *pipeReadWriteCloser) Close() error {
	p.writer.Close()
	return p.reader.Close()
}
