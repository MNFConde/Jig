package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"sync"
)

// startTUILog scopes the process loggers to the CLI's interactive run.
func startTUILog(stderr io.Writer) (*slog.Logger, func(error), error) {
	file, err := os.CreateTemp("", "jig-tui-*.log")
	if err != nil {
		return nil, nil, fmt.Errorf("无法创建 TUI 运行日志，请检查系统临时目录是否可写: %w", err)
	}

	sink := &tuiLogSink{file: file}
	logger := slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{ReplaceAttr: safeTUILogAttr}))
	previousLogger, previousOutput, previousFlags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(logger)
	log.SetOutput(dependencyLog{logger})
	logger.Info("jig tui started")

	return logger, func(runErr error) {
		if runErr != nil {
			logger.Warn("jig tui exited with error")
		} else {
			logger.Info("jig tui exited")
		}
		slog.SetDefault(previousLogger)
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
		if err := sink.close(); err != nil {
			fmt.Fprintf(stderr, "TUI 运行日志可能不完整：%v\n", err)
		}
		fmt.Fprintf(stderr, "TUI 运行日志：%s\n", file.Name())
	}, nil
}

// Store only known observations and metadata, with no user or upstream text.
func safeTUILogAttr(_ []string, attr slog.Attr) slog.Attr {
	switch attr.Key {
	case slog.MessageKey:
		switch attr.Value.String() {
		case "jig model call", "jig tool call", "jig specialist call failed", "jig specialist call completed",
			"jig tui started", "jig tui exited", "jig tui exited with error", "jig tui operation", "dependency warning":
			return attr
		default:
			return slog.String(slog.MessageKey, "runtime observation")
		}
	case slog.TimeKey, slog.LevelKey, "duration_ms", "bytes", "agent", "tool", "status", "error_code", "mode", "operation":
		return attr
	default:
		return slog.Attr{}
	}
}

type dependencyLog struct{ logger *slog.Logger }

func (l dependencyLog) Write(p []byte) (int, error) {
	l.logger.Warn("dependency warning")
	return len(p), nil
}

// slog doesn't surface writer errors. Keep them for the exit report.
type tuiLogSink struct {
	mu   sync.Mutex
	file *os.File
	err  error
}

func (s *tuiLogSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.file.Write(p)
	s.err = err
	return n, err
}

func (s *tuiLogSink) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(s.err, s.file.Close())
}
