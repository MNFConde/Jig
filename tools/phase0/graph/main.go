package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
)

const (
	einoVersion         = "v0.9.23"
	sqliteDriverVersion = "modernc.org/sqlite v1.54.0"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || isHelp(args[0]) {
		printUsage(os.Stdout)
		return nil
	}

	switch args[0] {
	case "version":
		return writeJSON(map[string]any{
			"go":            runtime.Version(),
			"eino":          einoVersion,
			"sqlite_driver": sqliteDriverVersion,
		})
	case "seed":
		return runSeed(args[1:])
	case "step":
		return runStep(args[1:])
	case "fork":
		return runFork(args[1:])
	case "prepare-bench":
		return runPrepareBench(args[1:])
	case "verify":
		return runVerify(args[1:])
	default:
		if isHelp(args[0]) {
			printUsage(os.Stdout)
			return nil
		}
		return fmt.Errorf("unknown command %q; run with --help", args[0])
	}
}

func runSeed(args []string) error {
	flags := newFlags("seed")
	dbPath := flags.String("db", "", "SQLite database path (put scratch files on a native Linux filesystem, e.g. /tmp)")
	sessionID := flags.String("session", "", "new session identifier")
	prompt := flags.String("prompt", defaultWorkflow().Prompt, "fixed prompt to snapshot into this session")
	version := flags.String("version", defaultWorkflow().Version, "workflow snapshot version")
	steps := flags.Int("steps", 2, "number of plan steps in the fixed workflow")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *dbPath == "" || *sessionID == "" {
		return errors.New("seed requires --db and --session")
	}

	spec := defaultWorkflow()
	spec.Version = *version
	spec.Prompt = *prompt
	spec.TotalSteps = *steps
	db, err := openDatabase(*dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := seedSession(context.Background(), db, *sessionID, spec, "")
	if err != nil {
		return err
	}
	return writeJSON(result)
}

func runStep(args []string) error {
	flags := newFlags("step")
	dbPath := flags.String("db", "", "SQLite database path")
	sessionID := flags.String("session", "", "session identifier")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *dbPath == "" || *sessionID == "" {
		return errors.New("step requires --db and --session")
	}
	db, err := openDatabase(*dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := advanceSession(context.Background(), db, *sessionID)
	if err != nil {
		return err
	}
	return writeJSON(result)
}

func runFork(args []string) error {
	flags := newFlags("fork")
	dbPath := flags.String("db", "", "SQLite database path")
	sourceID := flags.String("from", "", "session whose current checkpoint is copied")
	newID := flags.String("session", "", "new branch identifier")
	renamePlan := flags.String("rename-plan", "", "probe-only topology mutation for incompatibility testing")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *dbPath == "" || *sourceID == "" || *newID == "" {
		return errors.New("fork requires --db, --from, and --session")
	}
	db, err := openDatabase(*dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := forkSession(context.Background(), db, *sourceID, *newID, *renamePlan)
	if err != nil {
		return err
	}
	return writeJSON(result)
}

func runPrepareBench(args []string) error {
	flags := newFlags("prepare-bench")
	dbPath := flags.String("db", "", "SQLite database path")
	prefix := flags.String("prefix", "sample", "prefix used for generated session IDs")
	count := flags.Int("count", 30, "number of sessions to seed")
	steps := flags.Int("steps", 1, "plan steps per benchmark session")
	prompt := flags.String("prompt", defaultWorkflow().Prompt, "fixed prompt stored in each session")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *dbPath == "" {
		return errors.New("prepare-bench requires --db")
	}
	if *count < 1 || *count > 1000 {
		return errors.New("--count must be between 1 and 1000")
	}
	if strings.TrimSpace(*prefix) == "" {
		return errors.New("--prefix cannot be empty")
	}
	db, err := openDatabase(*dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	ids := make([]string, 0, *count)
	for i := 1; i <= *count; i++ {
		id := fmt.Sprintf("%s-%d", *prefix, i)
		spec := defaultWorkflow()
		spec.Prompt = *prompt
		spec.TotalSteps = *steps
		if _, err := seedSession(context.Background(), db, id, spec, ""); err != nil {
			return fmt.Errorf("seeding benchmark session %s: %w", id, err)
		}
		ids = append(ids, id)
	}
	return writeJSON(map[string]any{
		"sessions": ids,
		"count":    len(ids),
		"status":   "ready",
	})
}

func runVerify(args []string) error {
	flags := newFlags("verify")
	keepDir := flags.String("keep-dir", "", "optional directory for retaining temporary verification databases")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	return verifyAll(*keepDir)
}

func newFlags(name string) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	return flags
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printCommandUsage(os.Stdout, flags.Name())
			return nil
		}
		return fmt.Errorf("%s: %w", flags.Name(), err)
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("%s: unexpected arguments: %s", flags.Name(), strings.Join(flags.Args(), " "))
	}
	return nil
}

func isHelp(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "help"
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Jig Eino Graph phase 0 probe")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  version       Print pinned runtime dependency versions")
	fmt.Fprintln(w, "  seed          Create a session and pause before its first plan node")
	fmt.Fprintln(w, "  step          Resume and run one plan/action/verify cycle")
	fmt.Fprintln(w, "  fork          Copy a paused session checkpoint to a new session ID")
	fmt.Fprintln(w, "  prepare-bench Create repeated one-step sessions for external timing")
	fmt.Fprintln(w, "  verify        Run the 0.1/0.2/0.3/0.6 acceptance probe")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Run `graph-probe <command> --help` for command flags.")
}

func printCommandUsage(w io.Writer, command string) {
	switch command {
	case "seed":
		fmt.Fprintln(w, "seed --db PATH --session ID [--prompt TEXT] [--version V] [--steps N]")
	case "step":
		fmt.Fprintln(w, "step --db PATH --session ID")
	case "fork":
		fmt.Fprintln(w, "fork --db PATH --from ID --session NEW_ID [--rename-plan NODE]")
	case "prepare-bench":
		fmt.Fprintln(w, "prepare-bench --db PATH [--prefix P] [--count N] [--steps N] [--prompt TEXT]")
	case "verify":
		fmt.Fprintln(w, "verify [--keep-dir PATH]")
	default:
		printUsage(w)
	}
}

func writeJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func randomInstanceID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("generating process instance ID: %w", err)
	}
	return hex.EncodeToString(bytes[:]), nil
}

func jsonMarshal(value any) ([]byte, error) {
	return json.Marshal(value)
}

func jsonUnmarshal(data []byte, target any) error {
	return json.Unmarshal(data, target)
}

func osGetpid() int {
	return os.Getpid()
}
