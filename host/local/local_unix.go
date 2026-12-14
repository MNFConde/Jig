//go:build linux || darwin

// Package local provides private local-only transport for the workflow host.
package local

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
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
	"sync"
	"syscall"
)

const (
	SocketFileName = "host.sock"
	TokenFileName  = "token"
)

var ErrUnavailable = errors.New("host local: private Unix socket unavailable")

// Listen creates a private HTTP Unix socket and a per-process bearer token.
// The caller can read TokenFileName from dir to authenticate its requests.
// Closing the returned listener removes only the socket and token created here.
func Listen(dir string, handler http.Handler) (net.Listener, http.Handler, error) {
	if handler == nil {
		return nil, nil, errors.New("host local: handler is required")
	}
	privateDir, err := ensurePrivateDir(dir)
	if err != nil {
		return nil, nil, err
	}
	socketPath := filepath.Join(privateDir, SocketFileName)
	tokenPath := filepath.Join(privateDir, TokenFileName)
	if _, err := os.Lstat(socketPath); err == nil {
		return nil, nil, errors.New("host local: socket path already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("host local: inspect socket path: %w", err)
	}

	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, nil, fmt.Errorf("host local: generate token: %w", err)
	}
	tokenText := hex.EncodeToString(token[:])
	tokenFile, err := os.OpenFile(tokenPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("host local: create token file: %w", err)
	}
	tokenInfo, err := tokenFile.Stat()
	if err == nil {
		err = tokenFile.Chmod(0o600)
	}
	if err == nil {
		_, err = io.WriteString(tokenFile, tokenText)
	}
	if err == nil {
		err = tokenFile.Sync()
	}
	closeErr := tokenFile.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		removeIfSame(tokenPath, tokenInfo)
		return nil, nil, fmt.Errorf("host local: write token file: %w", err)
	}

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		removeIfSame(tokenPath, tokenInfo)
		return nil, nil, fmt.Errorf("host local: listen on Unix socket: %w", err)
	}
	unixListener, ok := listener.(*net.UnixListener)
	if !ok {
		listener.Close()
		removeIfSame(tokenPath, tokenInfo)
		return nil, nil, errors.New("host local: listener is not a Unix socket")
	}
	unixListener.SetUnlinkOnClose(false)
	socketInfo, err := os.Lstat(socketPath)
	if err != nil {
		listener.Close()
		removeIfSame(tokenPath, tokenInfo)
		return nil, nil, fmt.Errorf("host local: inspect listener socket: %w", err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		listener.Close()
		removeIfSame(socketPath, socketInfo)
		removeIfSame(tokenPath, tokenInfo)
		return nil, nil, fmt.Errorf("host local: secure socket mode: %w", err)
	}
	socketInfo, err = os.Lstat(socketPath)
	if err == nil {
		err = validateSocketInfo(socketInfo)
	}
	if err != nil {
		listener.Close()
		removeIfSame(socketPath, socketInfo)
		removeIfSame(tokenPath, tokenInfo)
		return nil, nil, fmt.Errorf("host local: validate listener socket: %w", err)
	}
	return &managedListener{
		Listener:   listener,
		socketPath: socketPath,
		tokenPath:  tokenPath,
		socketInfo: socketInfo,
		tokenInfo:  tokenInfo,
	}, bearerHandler(tokenText, handler), nil
}

// ValidateDir checks that dir is an existing private directory suitable for
// the host socket and token. It does not create or change filesystem entries.
func ValidateDir(dir string) error {
	return validatePrivateDir(dir)
}

// DialTransport returns an HTTP transport that can dial only the validated
// Unix socket. It never uses a proxy or falls back to a TCP connection.
func DialTransport(socket string) (*http.Transport, error) {
	path, err := absolutePath(socket)
	if err != nil {
		return nil, err
	}
	if err := validatePrivateDir(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("host local: socket directory is not private: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("host local: inspect Crush socket: %w", err)
	}
	if err := validateSocketInfo(info); err != nil {
		return nil, fmt.Errorf("host local: invalid Crush socket: %w", err)
	}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			if network != "tcp" {
				return nil, ErrUnavailable
			}
			if err := validateSocketPath(path, info); err != nil {
				return nil, err
			}
			conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
			if err != nil {
				return nil, err
			}
			if err := validateSocketPath(path, info); err != nil {
				conn.Close()
				return nil, err
			}
			return conn, nil
		},
		ForceAttemptHTTP2: false,
	}, nil
}

func bearerHandler(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values("Authorization")
		if len(values) != 1 || !validBearer(values[0], token) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"unauthorized","message":"authentication required"}`)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func validBearer(header, token string) bool {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	provided := strings.TrimPrefix(header, prefix)
	return subtle.ConstantTimeCompare([]byte(provided), []byte(token)) == 1
}

type managedListener struct {
	net.Listener
	socketPath string
	tokenPath  string
	socketInfo os.FileInfo
	tokenInfo  os.FileInfo
	once       sync.Once
	closeErr   error
}

func (l *managedListener) Close() error {
	l.once.Do(func() {
		l.closeErr = l.Listener.Close()
		l.closeErr = errors.Join(l.closeErr, removeIfSame(l.socketPath, l.socketInfo), removeIfSame(l.tokenPath, l.tokenInfo))
	})
	return l.closeErr
}

func ensurePrivateDir(dir string) (string, error) {
	path, err := absolutePath(dir)
	if err != nil {
		return "", err
	}
	if err := validateTrustedParents(filepath.Dir(path)); err != nil {
		return "", fmt.Errorf("host local: untrusted directory parent: %w", err)
	}
	if err := validatePrivateDir(path); err == nil {
		return path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("host local: private directory required: %w", err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("host local: create private directory: %w", err)
		}
		if err := validatePrivateDir(path); err != nil {
			return "", fmt.Errorf("host local: verify private directory: %w", err)
		}
		return path, nil
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return "", fmt.Errorf("host local: secure private directory: %w", err)
	}
	if err := validatePrivateDir(path); err != nil {
		return "", fmt.Errorf("host local: verify private directory: %w", err)
	}
	return path, nil
}

func validatePrivateDir(path string) error {
	abs, err := absolutePath(path)
	if err != nil {
		return err
	}
	if err := validateTrustedParents(filepath.Dir(abs)); err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("directory is not a real directory")
	}
	uid, err := ownerUID(info)
	if err != nil {
		return err
	}
	if uid != uint64(os.Geteuid()) || info.Mode().Perm() != 0o700 || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return errors.New("directory must be owned by the current user with mode 0700")
	}
	return nil
}

func validateTrustedParents(path string) error {
	abs, err := absolutePath(path)
	if err != nil {
		return err
	}
	current := string(filepath.Separator)
	relative := strings.TrimPrefix(filepath.Clean(abs), current)
	for _, component := range strings.Split(relative, string(filepath.Separator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("parent %q is not a real directory", current)
		}
		uid, err := ownerUID(info)
		if err != nil {
			return err
		}
		if uid != 0 && uid != uint64(os.Geteuid()) {
			return fmt.Errorf("parent %q has an untrusted owner", current)
		}
		mode := info.Mode()
		writableByOthers := mode.Perm()&0o022 != 0
		stickyTmp := uid == 0 && mode&os.ModeSticky != 0 && mode.Perm()&0o002 != 0
		if writableByOthers && !stickyTmp {
			return fmt.Errorf("parent %q is writable by another user", current)
		}
	}
	return nil
}

func validateSocketInfo(info os.FileInfo) error {
	if info == nil || info.Mode()&os.ModeSocket == 0 || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("path is not a Unix socket")
	}
	uid, err := ownerUID(info)
	if err != nil {
		return err
	}
	if uid != uint64(os.Geteuid()) || info.Mode().Perm() != 0o600 {
		return errors.New("socket must be owned by the current user with mode 0600")
	}
	return nil
}

func validateSocketPath(path string, expected os.FileInfo) error {
	if err := validatePrivateDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("host local: socket directory changed: %w", err)
	}
	current, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("host local: inspect socket before dialing: %w", err)
	}
	if err := validateSocketInfo(current); err != nil {
		return fmt.Errorf("host local: socket changed: %w", err)
	}
	if !os.SameFile(expected, current) {
		return errors.New("host local: socket identity changed")
	}
	return nil
}

func ownerUID(info os.FileInfo) (uint64, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return 0, errors.New("host local: filesystem owner is unavailable")
	}
	return uint64(stat.Uid), nil
}

func absolutePath(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) {
		return "", errors.New("host local: absolute path is required")
	}
	clean := filepath.Clean(path)
	if runtime.GOOS == "darwin" && (clean == "/var" || strings.HasPrefix(clean, "/var/")) {
		realVar, err := filepath.EvalSymlinks("/var")
		if err != nil {
			return "", fmt.Errorf("host local: resolve /var: %w", err)
		}
		if clean == "/var" {
			return realVar, nil
		}
		return filepath.Clean(filepath.Join(realVar, strings.TrimPrefix(clean, "/var/"))), nil
	}
	return clean, nil
}

func removeIfSame(path string, expected os.FileInfo) error {
	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if expected == nil || !os.SameFile(expected, current) {
		return nil
	}
	return os.Remove(path)
}
