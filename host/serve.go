package host

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"jig/host/crush"
	"jig/host/local"
)

// Serve keeps workflow execution independent of the lifetime of UI requests.
func Serve(ctx context.Context, dir, state, socket string, definition []byte, allow [][]string) error {
	return ServeWithEdit(ctx, dir, state, socket, definition, allow, "", "")
}

func ServeWithEdit(ctx context.Context, dir, state, socket string, definition []byte, allow [][]string, file, writer string) error {
	return ServeInteractive(ctx, dir, state, socket, definition, allow, file, writer, false)
}
func ServeInteractive(ctx context.Context, dir, state, socket string, definition []byte, allow [][]string, file, writer string, interactive bool) error {
	state, err := filepath.Abs(state)
	if err != nil || local.ValidateDir(state) != nil {
		return errBinding
	}
	if !filepath.IsAbs(socket) {
		return errDenied
	}
	// Pin each execution to one socket identity. A later attempt may attach
	// to a restarted service only after validating its new private endpoint.
	h, err := openMode(ctx, dir, state, definition, allow, func() remote {
		tr, err := local.DialTransport(socket)
		if err != nil {
			return crush.New(nil)
		}
		tr.DisableKeepAlives = true
		return crush.New(tr)
	}, editPolicy{file, writer}, interactive)
	if err != nil {
		return err
	}
	defer h.Close()
	if err = clearStale(state); err != nil {
		return err
	}
	ln, handler, err := local.Listen(state, h.handler())
	if err != nil {
		return err
	}
	defer ln.Close()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err = server.Shutdown(shutdown)
		if err != nil {
			_ = server.Close()
		}
		<-done
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// clearStale runs only under the state directory lock. Refuse to replace a
// live listener, a symlink or an unrelated file after an unclean shutdown.
func clearStale(state string) error {
	sock := filepath.Join(state, local.SocketFileName)
	token := filepath.Join(state, local.TokenFileName)
	info, err := os.Lstat(sock)
	if err == nil {
		if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
			return errBinding
		}
		conn, err := net.DialTimeout("unix", sock, time.Second)
		if err == nil {
			conn.Close()
			return errBinding
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return errBinding
		}
		if err = os.Remove(sock); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	info, err = os.Lstat(token)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 64 {
		return errBinding
	}
	data, err := os.ReadFile(token)
	if err != nil {
		return err
	}
	if _, err = hex.DecodeString(string(data)); err != nil {
		return errBinding
	}
	return os.Remove(token)
}
