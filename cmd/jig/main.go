package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"jig"
	"jig/session"
	jigtui "jig/tui"
	"jig/web"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

type options struct {
	database string
	format   string
}

type response struct {
	SessionID       string                   `json:"session_id,omitempty"`
	Revision        *int64                   `json:"revision,omitempty"`
	CheckpointID    string                   `json:"checkpoint_id,omitempty"`
	WorkflowVersion string                   `json:"workflow_version,omitempty"`
	Status          string                   `json:"status"`
	Diagnostic      string                   `json:"diagnostic,omitempty"`
	Events          *[]session.Event         `json:"events,omitempty"`
	Checkpoints     *[]session.Checkpoint    `json:"checkpoints,omitempty"`
	SummaryID       string                   `json:"summary_id,omitempty"`
	Sources         *[]session.MessageSource `json:"sources,omitempty"`
	Failure         *session.Failure         `json:"failure,omitempty"`
	Error           *responseError           `json:"error,omitempty"`
}

type responseError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func sessionResponse(state session.Session) response {
	if state.ID == "" {
		return response{}
	}
	return response{
		SessionID: state.ID, Revision: new(state.Revision), Status: state.Status,
		CheckpointID: state.CheckpointID, WorkflowVersion: state.WorkflowVersion, Diagnostic: state.Diagnostic,
	}
}

type action func(context.Context, []string) (response, error)

func run(ctx context.Context, arguments []string, stdout, stderr io.Writer) int {
	var opts options
	var result response
	var called bool
	root := &cobra.Command{
		Use:           "jig",
		Short:         "Jig workflow-driven agent",
		Version:       "0.0.0-dev",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE:          showHelp,
	}
	root.SetArgs(arguments)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.CompletionOptions.DisableDefaultCmd = true
	root.PersistentFlags().StringVar(&opts.database, "db", "", "SQLite database path")
	root.PersistentFlags().StringVar(&opts.format, "format", "json", "output format (json or jsonl for events)")
	wrap := func(cmd *cobra.Command, operation action) {
		cmd.RunE = func(cmd *cobra.Command, args []string) (err error) {
			called = true
			if opts.format != "json" && (opts.format != "jsonl" || cmd.Name() != "events") {
				return fmt.Errorf("%w: format %q is unavailable for %s", session.ErrInvalid, opts.format, cmd.CommandPath())
			}
			result, err = operation(cmd.Context(), args)
			return err
		}
	}
	root.AddCommand(workflowCommands(opts.open, wrap), sessionCommands(opts.open, wrap), serveCommand(opts.open, wrap), editorCommand(opts.open, wrap), tuiCommand(opts.open))
	cmd, err := root.ExecuteContextC(ctx)
	if !called && err == nil {
		return 0
	}
	if !called {
		err = fmt.Errorf("%w: %w", session.ErrInvalid, err)
	}
	code := 0
	if err != nil {
		var errorCode string
		code, errorCode = classifyError(err)
		if result.Status == "" {
			result.Status = "error"
		}
		result.Error = &responseError{Code: errorCode, Message: err.Error()}
		fmt.Fprintln(stderr, err)
	}
	jsonl := opts.format == "jsonl" && cmd != nil && cmd.Name() == "events"
	if err := writeResponse(stdout, result, jsonl); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return code
}

func serveCommand(open openService, wrap bindAction) *cobra.Command {
	var address string
	cmd := &cobra.Command{Use: "serve", Short: "Run the HTTP API server", Args: cobra.NoArgs}
	cmd.Flags().StringVar(&address, "listen", "127.0.0.1:8080", "HTTP listen address")
	wrap(cmd, func(ctx context.Context, _ []string) (response, error) {
		if strings.TrimSpace(address) == "" {
			return response{}, fmt.Errorf("%w: listen address is required", session.ErrInvalid)
		}
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		server := &http.Server{Addr: address, Handler: web.New(svc), ReadHeaderTimeout: 5 * time.Second}
		closed := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = server.Shutdown(shutdownCtx)
			case <-closed:
			}
		}()
		err = server.ListenAndServe()
		close(closed)
		if errors.Is(err, http.ErrServerClosed) && ctx.Err() != nil {
			return response{Status: "stopped"}, nil
		}
		if err != nil {
			return response{}, err
		}
		return response{Status: "stopped"}, nil
	})
	return cmd
}

func editorCommand(open openService, wrap bindAction) *cobra.Command {
	var address, assets string
	var noBrowser bool
	cmd := &cobra.Command{Use: "editor", Short: "Open the local workflow editor", Args: cobra.NoArgs}
	cmd.Flags().StringVar(&address, "listen", "127.0.0.1:0", "editor HTTP listen address (loopback only)")
	cmd.Flags().StringVar(&assets, "assets", "", "built editor assets directory (defaults to web/dist beside the project or executable)")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the URL without launching a browser")
	wrap(cmd, func(ctx context.Context, _ []string) (response, error) {
		assetDir, err := resolveEditorAssets(assets)
		if err != nil {
			return response{}, err
		}
		if err := validateEditorListenAddress(address); err != nil {
			return response{}, err
		}
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return response{}, fmt.Errorf("listen for editor: %w", err)
		}
		if tcp, ok := listener.Addr().(*net.TCPAddr); !ok || !tcp.IP.IsLoopback() {
			_ = listener.Close()
			return response{}, fmt.Errorf("%w: editor listener must use a loopback IP address", session.ErrInvalid)
		}
		svc, err := open(ctx)
		if err != nil {
			_ = listener.Close()
			return response{}, err
		}
		defer svc.Close()
		editor := web.NewEditor(svc, os.DirFS(assetDir))
		server := &http.Server{Handler: editor.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
		url := "http://" + listener.Addr().String()
		fmt.Fprintf(cmd.ErrOrStderr(), "Jig editor: %s (Ctrl+C to stop)\n", url)
		if !noBrowser {
			if err := launchEditorBrowser(url); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Could not open browser automatically: %v\n", err)
			}
		}
		runCtx, cancelRun := context.WithCancel(ctx)
		defer cancelRun()
		var shutdownOnce sync.Once
		shutdownServer := func() {
			shutdownOnce.Do(func() {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := server.Shutdown(shutdownCtx); err != nil {
					_ = server.Close()
				}
			})
		}
		go func() {
			<-runCtx.Done()
			shutdownServer()
		}()
		idleDone := make(chan struct{})
		go func() {
			defer close(idleDone)
			editor.WaitForIdle(runCtx.Done())
			if runCtx.Err() == nil {
				shutdownServer()
			}
		}()
		err = server.Serve(listener)
		cancelRun()
		<-idleDone
		if errors.Is(err, http.ErrServerClosed) {
			return response{Status: "stopped"}, nil
		}
		return response{}, err
	})
	return cmd
}

func validateEditorListenAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: editor listen address must include a loopback host and port: %v", session.ErrInvalid, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%w: editor listener must use localhost or a loopback IP address", session.ErrInvalid)
	}
	return nil
}

func resolveEditorAssets(explicit string) (string, error) {
	if explicit != "" {
		absolute, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(filepath.Join(absolute, "index.html")); err != nil {
			return "", fmt.Errorf("editor assets %q are unavailable: %w", absolute, err)
		}
		return absolute, nil
	}
	var candidates []string
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "web", "dist"))
	}
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Dir(executable)
		candidates = append(candidates, filepath.Join(dir, "web", "dist"), filepath.Join(dir, "..", "web", "dist"))
	}
	for _, candidate := range candidates {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(absolute, "index.html")); err == nil {
			return absolute, nil
		}
	}
	return "", fmt.Errorf("editor assets not found; build the frontend with `pnpm --dir web build` or pass --assets DIR")
}

func launchEditorBrowser(url string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		command = exec.Command("open", url)
	default:
		command = exec.Command("xdg-open", url)
	}
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}

func tuiCommand(open openService) *cobra.Command {
	var serverURL, sessionID, workDir string
	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Open the interactive terminal interface",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var backend jigtui.Backend
			if serverURL != "" {
				remote, err := jigtui.NewHTTPBackend(serverURL)
				if err != nil {
					return err
				}
				backend = remote
			} else {
				service, err := open(cmd.Context())
				if err != nil {
					return err
				}
				defer service.Close()
				backend = jigtui.LocalBackend{Service: service}
			}
			if workDir == "" {
				workDir = "."
			}
			absolute, err := filepath.Abs(workDir)
			if err != nil {
				return fmt.Errorf("resolve work directory: %w", err)
			}
			return jigtui.Run(cmd.Context(), backend, absolute, sessionID)
		},
	}
	cmd.Flags().StringVar(&serverURL, "server", "", "connect to an existing Jig HTTP service")
	cmd.Flags().StringVar(&sessionID, "session", "", "open an existing session instead of creating one")
	cmd.Flags().StringVar(&workDir, "workdir", ".", "working directory for a newly created session")
	return cmd
}

func classifyError(err error) (int, string) {
	switch {
	case errors.Is(err, jig.ErrInvalidPlan):
		return 1, "invalid_plan"
	case errors.Is(err, session.ErrNotFound):
		return 2, "not_found"
	case errors.Is(err, session.ErrInvalid):
		return 2, "invalid_request"
	case errors.Is(err, session.ErrConflict):
		return 3, "conflict"
	case errors.Is(err, session.ErrPending):
		return 4, "pending_confirmation"
	case errors.Is(err, session.ErrContextUnavailable):
		return 2, "context_unavailable"
	default:
		return 1, "execution_error"
	}
}

func writeResponse(w io.Writer, result response, jsonl bool) error {
	enc := json.NewEncoder(w)
	if !jsonl {
		return enc.Encode(result)
	}
	if result.Events != nil {
		for _, event := range *result.Events {
			if err := enc.Encode(event); err != nil {
				return err
			}
		}
		result.Events = nil
	}
	return enc.Encode(struct {
		Type string `json:"type"`
		response
	}{Type: "result", response: result})
}

func (o *options) open(ctx context.Context) (*jig.Service, error) {
	path := o.database
	if path == "" {
		dataHome := os.Getenv("XDG_DATA_HOME")
		if dataHome == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			dataHome = filepath.Join(home, ".local", "share")
		}
		path = filepath.Join(dataHome, "jig", "state.db")
	}
	return jig.Open(ctx, path)
}

type openService func(context.Context) (*jig.Service, error)
type bindAction func(*cobra.Command, action)

func showHelp(cmd *cobra.Command, _ []string) error {
	return cmd.Help()
}

func workflowCommands(open openService, wrap bindAction) *cobra.Command {
	group := &cobra.Command{Use: "workflow", Short: "Validate and publish workflows", Args: cobra.NoArgs, RunE: showHelp}
	for _, name := range []string{"validate", "publish"} {
		cmd := &cobra.Command{Use: name + " FILE", Args: cobra.ExactArgs(1)}
		wrap(cmd, func(ctx context.Context, args []string) (response, error) {
			payload, err := os.ReadFile(args[0])
			if err != nil {
				return response{}, fmt.Errorf("%w: read workflow: %w", session.ErrInvalid, err)
			}
			publish := jig.ValidateWorkflow
			if name == "publish" {
				service, err := open(ctx)
				if err != nil {
					return response{}, err
				}
				defer service.Close()
				publish = service.PublishWorkflow
			}
			result, err := publish(ctx, payload)
			return response{WorkflowVersion: result.Version, Status: result.Status}, err
		})
		group.AddCommand(cmd)
	}
	return group
}

func sessionCommands(open openService, wrap bindAction) *cobra.Command {
	group := &cobra.Command{Use: "session", Short: "Create, advance and inspect sessions", Args: cobra.NoArgs, RunE: showHelp}
	group.AddCommand(failureCommand(open, wrap), confirmCommand(open, wrap), retryCommand(open, wrap))
	var directory string
	create := &cobra.Command{Use: "create", Args: cobra.NoArgs}
	create.Flags().StringVar(&directory, "workdir", ".", "working directory for configured commands")
	wrap(create, func(ctx context.Context, _ []string) (response, error) {
		service, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer service.Close()
		state, err := service.Create(ctx, directory)
		return sessionResponse(state), err
	})
	group.AddCommand(create)
	for _, name := range []string{"add", "step", "resume", "status", "events"} {
		cmd := &cobra.Command{Use: name, Args: cobra.NoArgs}
		var id, text string
		var revision, after int64
		mutates := name == "add" || name == "step" || name == "resume"
		cmd.Flags().StringVar(&id, "session", "", "session ID")
		if mutates {
			cmd.Flags().Int64Var(&revision, "revision", -1, "expected session revision")
		}
		if name == "add" {
			cmd.Flags().StringVar(&text, "text", "", "message text")
		}
		if name == "events" {
			cmd.Flags().Int64Var(&after, "after", 0, "exclusive event sequence cursor")
		}
		wrap(cmd, func(ctx context.Context, _ []string) (response, error) {
			if strings.TrimSpace(id) == "" {
				return response{}, fmt.Errorf("%w: --session is required", session.ErrInvalid)
			}
			if mutates && revision < 0 {
				return response{}, fmt.Errorf("%w: --revision must be nonnegative", session.ErrInvalid)
			}
			service, err := open(ctx)
			if err != nil {
				return response{}, err
			}
			defer service.Close()
			switch name {
			case "add":
				state, err := service.Append(ctx, id, revision, text)
				return sessionResponse(state), err
			case "step", "resume":
				state, err := service.Advance(ctx, id, revision)
				return sessionResponse(state), err
			case "events":
				state, events, err := service.ReadEvents(ctx, id, after)
				result := sessionResponse(state)
				if err == nil {
					if events == nil {
						events = []session.Event{}
					}
					result.Events = &events
				}
				return result, err
			default:
				state, err := service.Status(ctx, id)
				return sessionResponse(state), err
			}
		})
		group.AddCommand(cmd)
	}
	group.AddCommand(historyCommands(open, wrap).Commands()...)
	return group
}
