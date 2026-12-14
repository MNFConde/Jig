//go:build linux || darwin

package jigwire

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	hostSocketName = "host.sock"
	hostTokenName  = "token"
)

type hostInfo struct {
	ProtocolVersion int      `json:"protocol_version"`
	WorkspaceID     string   `json:"workspace_id"`
	Path            string   `json:"path"`
	WorkflowID      string   `json:"workflow_id"`
	Capabilities    []string `json:"capabilities"`
}

// Connect validates the private host endpoint, then verifies that the host
// serves the given local workspace and exposes the interactive protocol.
func Connect(state, workspace string) (*Client, error) {
	statePath, err := canonicalAbsolute(state)
	if err != nil {
		return nil, errors.New("host state must be an absolute private directory")
	}
	stateInfo, err := validatePrivateDir(statePath)
	if err != nil {
		return nil, errors.New("host state must be an absolute private directory")
	}
	workspacePath, workspaceInfo, err := resolveWorkspace(workspace)
	if err != nil {
		return nil, errors.New("workspace must be an absolute local directory")
	}
	if pathWithin(workspacePath, statePath) {
		return nil, errors.New("host state must be outside the workspace")
	}
	socketPath := filepath.Join(statePath, hostSocketName)
	socketInfo, err := validateSocket(socketPath)
	if err != nil {
		return nil, errors.New("host socket is invalid")
	}
	token, err := readToken(filepath.Join(statePath, hostTokenName))
	if err != nil {
		return nil, errors.New("host token is invalid")
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: 4 * time.Second,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			if network != "tcp" {
				return nil, errors.New("private host transport is unavailable")
			}
			if err := validateEndpoint(statePath, stateInfo, socketPath, socketInfo); err != nil {
				return nil, errors.New("host endpoint changed")
			}
			conn, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "unix", socketPath)
			if err != nil {
				return nil, errors.New("host is unavailable")
			}
			if err := validateEndpoint(statePath, stateInfo, socketPath, socketInfo); err != nil {
				_ = conn.Close()
				return nil, errors.New("host endpoint changed")
			}
			return conn, nil
		},
	}
	c := &Client{
		bearer: token,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	var info hostInfo
	if err := c.Do(http.MethodGet, "/v1/host", nil, &info); err != nil {
		return nil, fmt.Errorf("connect to host: %w", err)
	}
	if info.ProtocolVersion != 1 {
		return nil, errors.New("host protocol version is unsupported (HTTP 200)")
	}
	expectedWorkspaceID, ok := workspaceID(workspacePath, workspaceInfo)
	if !ok || info.WorkspaceID != expectedWorkspaceID || !sameWorkspace(info.Path, workspacePath, workspaceInfo) {
		return nil, errors.New("host workspace does not match (HTTP 200)")
	}
	if !hasCapability(info.Capabilities, "interactive") {
		return nil, errors.New("host interactive capability is unavailable (HTTP 200)")
	}
	if info.WorkflowID == "" {
		return nil, errors.New("host workflow version is unavailable (HTTP 200)")
	}
	c.WorkspaceID = info.WorkspaceID
	c.WorkflowID = info.WorkflowID
	return c, nil
}

func hasCapability(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func sameWorkspace(hostPath, workspacePath string, workspaceInfo os.FileInfo) bool {
	if hostPath == "" || !filepath.IsAbs(hostPath) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(hostPath)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(workspacePath) {
		return false
	}
	info, err := os.Stat(resolved)
	return err == nil && info.IsDir() && os.SameFile(workspaceInfo, info)
}

func workspaceID(dir string, info os.FileInfo) (string, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return "", false
	}
	binding := fmt.Sprintf("%s:%d:%d", dir, stat.Dev, stat.Ino)
	id := sha256.Sum256([]byte(binding))
	return hex.EncodeToString(id[:]), true
}

func resolveWorkspace(path string) (string, os.FileInfo, error) {
	if path == "" || !filepath.IsAbs(path) {
		return "", nil, errors.New("absolute path required")
	}
	path, err := canonicalAbsolute(path)
	if err != nil {
		return "", nil, err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", nil, errors.New("workspace is not a directory")
	}
	return filepath.Clean(resolved), info, nil
}

func validatePrivateDir(path string) (os.FileInfo, error) {
	if err := validateTrustedParents(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return nil, errors.New("invalid private directory")
	}
	uid, err := ownerUID(info)
	if err != nil || uid != uint64(os.Geteuid()) {
		return nil, errors.New("invalid private directory owner")
	}
	return info, nil
}

func validateTrustedParents(path string) error {
	path, err := canonicalAbsolute(path)
	if err != nil {
		return err
	}
	current := string(filepath.Separator)
	relative := strings.TrimPrefix(filepath.Clean(path), current)
	for _, component := range strings.Split(relative, string(filepath.Separator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("untrusted directory parent")
		}
		uid, err := ownerUID(info)
		if err != nil || (uid != 0 && uid != uint64(os.Geteuid())) {
			return errors.New("untrusted directory parent owner")
		}
		mode := info.Mode()
		writableByOthers := mode.Perm()&0o022 != 0
		stickyTmp := uid == 0 && mode&os.ModeSticky != 0 && mode.Perm()&0o002 != 0
		if writableByOthers && !stickyTmp {
			return errors.New("untrusted directory parent permissions")
		}
	}
	return nil
}

func validateSocket(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 {
		return nil, errors.New("invalid host socket")
	}
	uid, err := ownerUID(info)
	if err != nil || uid != uint64(os.Geteuid()) {
		return nil, errors.New("invalid host socket owner")
	}
	return info, nil
}

func validateEndpoint(state string, stateInfo os.FileInfo, socket string, socketInfo os.FileInfo) error {
	currentState, err := validatePrivateDir(state)
	if err != nil || !os.SameFile(stateInfo, currentState) {
		return errors.New("host state changed")
	}
	currentSocket, err := validateSocket(socket)
	if err != nil || !os.SameFile(socketInfo, currentSocket) {
		return errors.New("host socket changed")
	}
	return nil
}

func readToken(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !validTokenInfo(info) {
		return "", errors.New("invalid host token file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	openedInfo, err := f.Stat()
	if err != nil || !os.SameFile(info, openedInfo) || !validTokenInfo(openedInfo) {
		return "", errors.New("host token changed")
	}
	data, err := io.ReadAll(io.LimitReader(f, 65))
	if err != nil || len(data) != 64 {
		return "", errors.New("invalid host token size")
	}
	decoded, err := hex.DecodeString(string(data))
	if err != nil || len(decoded) != 32 {
		return "", errors.New("invalid host token")
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || !validTokenInfo(current) {
		return "", errors.New("host token changed")
	}
	return string(data), nil
}

func validTokenInfo(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || info.Size() != 64 {
		return false
	}
	uid, err := ownerUID(info)
	return err == nil && uid == uint64(os.Geteuid())
}

func ownerUID(info os.FileInfo) (uint64, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return 0, errors.New("filesystem owner is unavailable")
	}
	return uint64(stat.Uid), nil
}

func canonicalAbsolute(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) {
		return "", errors.New("absolute path required")
	}
	clean := filepath.Clean(path)
	if runtime.GOOS == "darwin" && (clean == "/var" || strings.HasPrefix(clean, "/var/")) {
		realVar, err := filepath.EvalSymlinks("/var")
		if err != nil {
			return "", err
		}
		if clean == "/var" {
			return realVar, nil
		}
		return filepath.Clean(filepath.Join(realVar, strings.TrimPrefix(clean, "/var/"))), nil
	}
	return clean, nil
}

func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}
