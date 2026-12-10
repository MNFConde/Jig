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
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"jig/config"
	"jig/core"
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
	database    string
	databaseSet bool
	resolved    config.Config
	format      string
	modelInput  map[string]string
	modelError  string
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
	Definition      json.RawMessage          `json:"definition,omitempty"`
	Error           *responseError           `json:"error,omitempty"`
	Clarification   *session.Clarification   `json:"clarification,omitempty"`
	Kind            string                   `json:"kind,omitempty"`
	Session         *session.Session         `json:"session,omitempty"`
	Recovery        *[]string                `json:"recovery,omitempty"`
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
		Clarification: state.Clarification,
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
		Version:       "0.1.0",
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
	for _, name := range []string{"model", "model-base-url", "api-key-env", "model-timeout-ms"} {
		root.PersistentFlags().String(name, "", "runtime "+name)
	}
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
	migrate := &cobra.Command{Use: "migrate-db SOURCE DESTINATION", Short: "Copy a stopped database using a consistent SQLite backup", Args: cobra.ExactArgs(2)}
	wrap(migrate, func(ctx context.Context, args []string) (response, error) {
		if err := session.BackupDatabase(ctx, args[0], args[1]); err != nil {
			return response{}, err
		}
		return response{Status: "migrated"}, nil
	})
	root.AddCommand(migrate)
	configCmd := &cobra.Command{Use: "config", Short: "Show effective runtime configuration", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(opts.resolved.Redacted())
	}}
	for _, name := range []string{"workdir", "listen", "server"} {
		configCmd.Flags().String(name, "", "runtime "+name)
	}
	root.AddCommand(configCmd)
	root.AddCommand(workflowCommands(opts.open, wrap), sessionCommands(opts.open, wrap), serveCommand(opts.open, wrap, func() string { return opts.resolved.Values["workdir"].Value }, func() web.RuntimeConfig { return serverRuntimeConfig(opts.resolved) }), editorCommand(opts.open, wrap), tuiCommand(opts.open, func() (string, error) {
		return databasePath(opts.database, opts.databaseSet)
	}, func(ctx context.Context, backend jigtui.Backend, dir, id string, editorOptions jigtui.RunOptions) (runErr error) {
		logger, finishLog, err := startTUILog(stderr)
		if err != nil {
			return err
		}
		defer func() { finishLog(runErr) }()
		editorOptions.Logger = logger
		if local, ok := backend.(jigtui.LocalBackend); ok {
			backend = jigtui.NewLocalBackend(local.Service, localTUISettings(opts.resolved), validateRuntimeModelSetting)
		}
		if remote, ok := backend.(*jigtui.HTTPBackend); ok {
			remote.ClientValues = remoteClientSettings(opts.resolved, dir)
		}
		if local, ok := backend.(jigtui.LocalBackend); ok && (opts.modelError != "" || opts.resolved.Values["model"].Value == "") {
			if id != "" {
				editorOptions.RequireModelChoice = true
				return jigtui.RunWithOptions(ctx, backend, dir, id, editorOptions)
			}
			model, err := jigtui.SetupModel(ctx, opts.modelInput, opts.modelError, dir, validateSetupModel)
			if err != nil {
				return err
			}
			if err := local.SetRuntimeModel(ctx, model); err != nil {
				return err
			}
			editorOptions.PreferOfflineDemo = model == nil
		}
		return jigtui.RunWithOptions(ctx, backend, dir, id, editorOptions)
	}))
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		explicit := map[string]string{}
		for _, name := range []string{"db", "workdir", "model", "model-base-url", "api-key-env", "model-timeout-ms", "listen", "server"} {
			f := cmd.Flags().Lookup(name)
			if f == nil {
				f = cmd.InheritedFlags().Lookup(name)
			}
			if f != nil && f.Changed {
				explicit[name] = f.Value.String()
			}
		}
		opts.databaseSet = cmd.Flags().Changed("db") || cmd.InheritedFlags().Changed("db")
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		listen := "127.0.0.1:8080"
		if cmd.Name() == "editor" {
			listen = "127.0.0.1:0"
		}
		defaults := map[string]string{"db": filepath.Join(filepath.Dir(exe), "state.db"), "workdir": ".", "model-timeout-ms": "30000", "listen": listen}
		server := explicit["server"]
		if server == "" {
			server, _ = os.LookupEnv("JIG_SERVER")
		}
		remote := cmd.Name() == "tui" && server != ""
		lookup := os.LookupEnv
		if remote {
			for _, name := range []string{"db", "model", "model-base-url", "api-key-env", "model-timeout-ms", "listen"} {
				delete(explicit, name)
			}
			lookup = func(name string) (string, bool) {
				if name == "JIG_SERVER" || name == "JIG_WORKDIR" {
					return os.LookupEnv(name)
				}
				return "", false
			}
		}
		opts.resolved, err = config.Resolve(explicit, lookup, defaults, remote)
		if cmd.Name() == "tui" && !remote {
			modelNames := map[string]string{"model": "JIG_MODEL", "model-base-url": "JIG_MODEL_BASE_URL", "api-key-env": "JIG_API_KEY_ENV", "model-timeout-ms": "JIG_MODEL_TIMEOUT_MS"}
			opts.modelInput = make(map[string]string)
			for name, env := range modelNames {
				if v, ok := explicit[name]; ok {
					opts.modelInput[name] = v
				} else if v, ok := os.LookupEnv(env); ok {
					opts.modelInput[name] = v
				}
			}
			if err != nil {
				modelErr := err
				clean := make(map[string]string)
				for k, v := range explicit {
					if _, ok := modelNames[k]; !ok {
						clean[k] = v
					}
				}
				cleanLookup := func(name string) (string, bool) {
					for _, env := range modelNames {
						if name == env {
							return "", false
						}
					}
					return os.LookupEnv(name)
				}
				var cleanErr error
				opts.resolved, cleanErr = config.Resolve(clean, cleanLookup, defaults, false)
				if cleanErr == nil {
					opts.modelError = modelErr.Error()
					err = nil
				} else {
					err = cleanErr
				}
			}
		}
		if err != nil {
			return fmt.Errorf("%w: %v", session.ErrInvalid, err)
		}
		for _, name := range []string{"workdir", "listen", "server"} {
			if remote && name == "workdir" && opts.resolved.Values[name].Source == "default" {
				continue
			}
			if f := cmd.Flags().Lookup(name); f != nil {
				if err := f.Value.Set(opts.resolved.Values[name].Value); err != nil {
					return err
				}
			}
		}
		return nil
	}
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

func validateSetupModel(fields map[string]string) (*core.DefaultModelConfig, error) {
	explicit := map[string]string{"db": "setup.db", "model": fields["model"], "model-base-url": fields["model-base-url"]}
	keyEnv := fields["api-key-env"]
	if keyEnv != "" {
		if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(keyEnv) {
			return nil, errors.New("api-key-env: must name an environment variable")
		}
		explicit["api-key-env"] = "JIG_SETUP_CREDENTIAL_REFERENCE"
	}
	if fields["model-timeout-ms"] != "" {
		explicit["model-timeout-ms"] = fields["model-timeout-ms"]
	}
	lookup := func(name string) (string, bool) {
		if name == "JIG_SETUP_CREDENTIAL_REFERENCE" {
			return os.LookupEnv(keyEnv)
		}
		switch name {
		case "JIG_DB", "JIG_WORKDIR", "JIG_MODEL", "JIG_MODEL_BASE_URL", "JIG_API_KEY_ENV", "JIG_MODEL_TIMEOUT_MS", "JIG_LISTEN", "JIG_SERVER":
			return "", false
		}
		return os.LookupEnv(name)
	}
	cfg, err := config.Resolve(explicit, lookup, nil, false)
	if err != nil {
		return nil, errors.New(strings.ReplaceAll(err.Error(), "JIG_SETUP_CREDENTIAL_REFERENCE", keyEnv))
	}
	timeout, err := strconv.Atoi(cfg.Values["model-timeout-ms"].Value)
	if err != nil {
		return nil, err
	}
	return &core.DefaultModelConfig{Model: cfg.Values["model"].Value, BaseURL: cfg.Values["model-base-url"].Value, APIKeyEnv: keyEnv, TimeoutMS: timeout}, nil
}

func validateRuntimeModelSetting(model *core.DefaultModelConfig) (*core.DefaultModelConfig, error) {
	if model == nil {
		return nil, nil
	}
	fields := map[string]string{
		"model": model.Model, "model-base-url": model.BaseURL, "api-key-env": model.APIKeyEnv,
	}
	if model.TimeoutMS != 0 {
		fields["model-timeout-ms"] = strconv.Itoa(model.TimeoutMS)
	}
	validated, err := validateSetupModel(fields)
	if err != nil {
		return nil, fmt.Errorf("运行模型设置无效：%w", err)
	}
	return validated, nil
}

func serveCommand(open openService, wrap bindAction, workDir func() string, runtimeConfig func() web.RuntimeConfig) *cobra.Command {
	var address, directory string
	cmd := &cobra.Command{Use: "serve", Short: "Run the HTTP API server", Args: cobra.NoArgs}
	cmd.Flags().StringVar(&address, "listen", "127.0.0.1:8080", "HTTP listen address")
	cmd.Flags().StringVar(&directory, "workdir", ".", "default server working directory")
	wrap(cmd, func(ctx context.Context, _ []string) (response, error) {
		if strings.TrimSpace(address) == "" {
			return response{}, fmt.Errorf("%w: listen address is required", session.ErrInvalid)
		}
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		server := &http.Server{Addr: address, Handler: web.NewWithRuntimeConfig(svc, workDir(), runtimeConfig()), ReadHeaderTimeout: 5 * time.Second}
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
	var noBrowser, readyURL bool
	cmd := &cobra.Command{Use: "editor", Short: "Open the local workflow editor", Args: cobra.NoArgs}
	cmd.Flags().StringVar(&address, "listen", "127.0.0.1:0", "editor HTTP listen address (loopback only)")
	cmd.Flags().StringVar(&assets, "assets", "", "built editor assets directory (defaults to web/dist beside the project or executable)")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the URL without launching a browser")
	cmd.Flags().BoolVar(&readyURL, "ready-url", false, "write the started editor URL to stdout for TUI integration")
	_ = cmd.Flags().MarkHidden("ready-url")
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
		if readyURL {
			fmt.Fprintf(cmd.OutOrStdout(), "JIG_EDITOR_URL=%s\n", url)
		} else {
			fmt.Fprintf(cmd.ErrOrStderr(), "Jig editor: %s (Ctrl+C to stop)\n", url)
		}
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

func tuiCommand(open openService, editorDatabase func() (string, error), runTUI func(context.Context, jigtui.Backend, string, string, jigtui.RunOptions) error) *cobra.Command {
	var serverURL, sessionID, workDir, editorURL string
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
			if workDir == "" && serverURL == "" {
				workDir = "."
			}
			editorOptions := jigtui.RunOptions{EditorURL: editorURL, OpenBrowser: launchEditorBrowser}
			if serverURL == "" && runtime.GOOS == "linux" {
				if editorDatabase == nil {
					return fmt.Errorf("cannot resolve the database path for the TUI editor")
				}
				database, err := editorDatabase()
				if err != nil {
					return fmt.Errorf("resolve editor database: %w", err)
				}
				executable, err := os.Executable()
				if err != nil {
					return fmt.Errorf("resolve Jig executable for editor: %w", err)
				}
				editorOptions.StartEditor = func(ctx context.Context) (jigtui.EditorHandle, error) {
					return startEditorSubprocess(ctx, executable, database)
				}
			}
			return runTUI(cmd.Context(), backend, workDir, sessionID, editorOptions)
		},
	}
	cmd.Flags().StringVar(&serverURL, "server", "", "connect to an existing Jig HTTP service")
	cmd.Flags().StringVar(&sessionID, "session", "", "open an existing session instead of creating one")
	cmd.Flags().StringVar(&workDir, "workdir", "", "working directory for a newly created session")
	cmd.Flags().StringVar(&editorURL, "editor-url", "", "connect to a workflow editor using the same service and database")
	return cmd
}

func classifyError(err error) (int, string) {
	switch {
	case errors.Is(err, core.ErrInvalidPlan):
		return 1, "invalid_plan"
	case errors.Is(err, session.ErrNotFound):
		return 2, "not_found"
	case errors.Is(err, session.ErrInvalid):
		return 2, "invalid_request"
	case errors.Is(err, session.ErrConflict):
		return 3, "conflict"
	case errors.Is(err, session.ErrPending):
		return 4, "pending_confirmation"
	case errors.Is(err, session.ErrClarificationRequired):
		return 3, "clarification_required"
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

func (o *options) open(ctx context.Context) (*core.Service, error) {
	path, err := databasePath(o.database, o.databaseSet)
	if err != nil {
		return nil, err
	}
	svc, err := core.Open(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("database %q: %w; choose a writable path with --db or JIG_DB", path, err)
	}
	if o.resolved.Values == nil {
		o.resolved.Values = make(map[string]config.Value)
	}
	database := o.resolved.Values["db"]
	if database.Value != "" && filepath.Clean(database.Value) != filepath.Clean(path) && database.Source == "default" {
		database.Source = "legacy database selection"
	}
	database.Value = path
	o.resolved.Values["db"] = database
	if model := o.resolved.Values["model"].Value; model != "" {
		timeout, err := strconv.Atoi(o.resolved.Values["model-timeout-ms"].Value)
		if err != nil {
			svc.Close()
			return nil, err
		}
		svc.SetDefaultModel(&core.DefaultModelConfig{Model: model, BaseURL: o.resolved.Values["model-base-url"].Value, APIKeyEnv: o.resolved.Values["api-key-env"].Value, TimeoutMS: timeout})
	}
	return svc, nil
}

func serverRuntimeConfig(resolved config.Config) web.RuntimeConfig {
	redacted := resolved.Redacted()
	values := make(map[string]web.RuntimeSettingValue)
	for _, name := range []string{"workdir", "model", "model-base-url", "model-timeout-ms", "api-key-env", "listen"} {
		value := redacted.Values[name]
		values[name] = web.RuntimeSettingValue{Value: value.Value, Source: value.Source}
	}
	return web.RuntimeConfig{Values: values}
}

func localTUISettings(resolved config.Config) jigtui.RuntimeSettings {
	redacted := resolved.Redacted()
	values := make(map[string]jigtui.RuntimeValue)
	for _, name := range []string{"db", "workdir", "model", "model-base-url", "model-timeout-ms", "api-key-env", "listen"} {
		value := redacted.Values[name]
		values[name] = jigtui.RuntimeValue{Value: value.Value, Source: value.Source}
	}
	return jigtui.RuntimeSettings{Scope: "本地进程", Values: values, Supported: true}
}

func remoteClientSettings(resolved config.Config, workDir string) map[string]jigtui.RuntimeValue {
	server := resolved.Values["server"]
	requestedWorkDir := resolved.Values["workdir"]
	if workDir == "" {
		requestedWorkDir = config.Value{Value: "", Source: "未发送（使用服务端默认）"}
	} else {
		requestedWorkDir.Value = workDir
	}
	return map[string]jigtui.RuntimeValue{
		"server":  {Value: server.Value, Source: server.Source},
		"workdir": {Value: requestedWorkDir.Value, Source: requestedWorkDir.Source},
	}
}

func databasePath(explicit string, set bool) (string, error) {
	path := explicit
	source := "--db"
	if !set {
		path, set = os.LookupEnv("JIG_DB")
		source = "JIG_DB"
	}
	if set {
		if strings.TrimSpace(path) == "" {
			return "", fmt.Errorf("%w: %s must not be empty; provide a database path", session.ErrInvalid, source)
		}
		return filepath.Abs(path)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable for default database: %w; specify --db or JIG_DB", err)
	}
	path = filepath.Join(filepath.Dir(exe), "state.db")
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve legacy database: %w; specify --db or JIG_DB", err)
		}
		dataHome = filepath.Join(home, ".local", "share")
	}
	legacy, err := filepath.Abs(filepath.Join(dataHome, "jig", "state.db"))
	if err != nil {
		return "", err
	}
	return chooseDefaultDatabase(path, legacy)
}

func chooseDefaultDatabase(path, legacy string) (string, error) {
	inspect := func(name string) (os.FileInfo, error) {
		_, err := os.Lstat(name)
		if err != nil {
			return nil, err
		}
		return os.Stat(name)
	}
	newInfo, newErr := inspect(path)
	oldInfo, oldErr := inspect(legacy)
	if newErr != nil && !os.IsNotExist(newErr) {
		return "", fmt.Errorf("inspect database %q: %w", path, newErr)
	}
	if oldErr != nil && !os.IsNotExist(oldErr) {
		return "", fmt.Errorf("inspect legacy database %q: %w", legacy, oldErr)
	}
	// A dangling symlink is an existing but unusable database, never an absent one.
	if newErr != nil {
		if _, err := os.Lstat(path); err == nil {
			return "", fmt.Errorf("inspect database %q: %w", path, newErr)
		}
	}
	if oldErr != nil {
		if _, err := os.Lstat(legacy); err == nil {
			return "", fmt.Errorf("inspect legacy database %q: %w", legacy, oldErr)
		}
	}
	if oldErr == nil && !(newErr == nil && os.SameFile(newInfo, oldInfo)) {
		return "", fmt.Errorf("legacy database %q exists (new location %q); choose --db or JIG_DB explicitly, or back up and migrate it before using the new location", legacy, path)
	}
	return path, nil
}

type openService func(context.Context) (*core.Service, error)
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
			publish := core.ValidateWorkflow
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
	for _, name := range []string{"default", "active", "restore-default"} {
		cmd := &cobra.Command{Use: name, Args: cobra.NoArgs}
		wrap(cmd, func(ctx context.Context, _ []string) (response, error) {
			if name == "default" {
				result, err := core.ValidateWorkflow(ctx, core.DefaultWorkflow())
				return response{Status: "ok", WorkflowVersion: result.Version, Definition: core.DefaultWorkflow()}, err
			}
			service, err := open(ctx)
			if err != nil {
				return response{}, err
			}
			defer service.Close()
			if name == "restore-default" {
				result, err := service.RestoreDefaultWorkflow(ctx)
				return response{Status: result.Status, WorkflowVersion: result.Version}, err
			}
			definition, err := service.ActiveWorkflow(ctx)
			if err != nil {
				return response{}, err
			}
			raw, err := json.Marshal(definition)
			return response{Status: "ok", WorkflowVersion: definition.Version, Definition: raw}, err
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
	for _, name := range []string{"add", "input", "step", "resume", "status", "events"} {
		cmd := &cobra.Command{Use: name, Args: cobra.NoArgs}
		var id, text, intent string
		var revision, after int64
		mutates := name == "add" || name == "input" || name == "step" || name == "resume"
		cmd.Flags().StringVar(&id, "session", "", "session ID")
		if mutates {
			cmd.Flags().Int64Var(&revision, "revision", -1, "expected session revision")
		}
		if name == "add" || name == "input" {
			cmd.Flags().StringVar(&text, "text", "", "message text")
		}
		if name == "input" {
			cmd.Flags().StringVar(&intent, "intent", core.InputAuto, "input intent: auto or task")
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
			case "input":
				turn, err := service.Input(ctx, id, revision, text, intent)
				if err != nil {
					return sessionResponse(turn.Session), err
				}
				return response{Status: turn.Session.Status, Kind: turn.Kind, Session: &turn.Session, Recovery: &turn.Recovery}, nil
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
