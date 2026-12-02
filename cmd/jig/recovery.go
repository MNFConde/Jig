package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"jig/session"
)

func failureCommand(open openService, wrap bindAction) *cobra.Command {
	cmd := &cobra.Command{Use: "failure", Args: cobra.NoArgs}
	var id string
	cmd.Flags().StringVar(&id, "session", "", "session ID")
	wrap(cmd, func(ctx context.Context, _ []string) (response, error) {
		if strings.TrimSpace(id) == "" {
			return response{}, fmt.Errorf("%w: --session is required", session.ErrInvalid)
		}
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		failure, err := svc.Failure(ctx, id)
		if err != nil {
			return response{}, err
		}
		result := sessionResponse(failure.Session)
		result.Failure = &failure
		if len(failure.Events) > 0 {
			event := failure.Events[len(failure.Events)-1]
			if len(event.Data) > 0 {
				var detail struct {
					Message string `json:"message"`
				}
				if json.Unmarshal(event.Data, &detail) == nil {
					result.Diagnostic = detail.Message
				}
			}
		}
		return result, nil
	})
	return cmd
}

func confirmCommand(open openService, wrap bindAction) *cobra.Command {
	cmd := &cobra.Command{Use: "confirm", Args: cobra.NoArgs}
	var id, key, path string
	var revision int64
	cmd.Flags().StringVar(&id, "session", "", "session ID")
	cmd.Flags().Int64Var(&revision, "revision", -1, "expected session revision")
	cmd.Flags().StringVar(&key, "action", "", "action key")
	cmd.Flags().StringVar(&path, "result", "", "JSON CommandResult file")
	wrap(cmd, func(ctx context.Context, _ []string) (response, error) {
		if strings.TrimSpace(id) == "" || revision < 0 || strings.TrimSpace(key) == "" || strings.TrimSpace(path) == "" {
			return response{}, fmt.Errorf("%w: --session, nonnegative --revision, --action, and --result are required", session.ErrInvalid)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return response{}, fmt.Errorf("%w: read result file: %w", session.ErrInvalid, err)
		}
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		state, err := svc.Confirm(ctx, id, revision, key, data)
		return sessionResponse(state), err
	})
	return cmd
}

func retryCommand(open openService, wrap bindAction) *cobra.Command {
	cmd := &cobra.Command{Use: "retry", Args: cobra.NoArgs}
	var id, key string
	var revision int64
	cmd.Flags().StringVar(&id, "session", "", "session ID")
	cmd.Flags().Int64Var(&revision, "revision", -1, "expected session revision")
	cmd.Flags().StringVar(&key, "action", "", "action key for explicitly retrying an unresolved external action")
	wrap(cmd, func(ctx context.Context, _ []string) (response, error) {
		if strings.TrimSpace(id) == "" || revision < 0 {
			return response{}, fmt.Errorf("%w: --session and nonnegative --revision are required", session.ErrInvalid)
		}
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		state, err := svc.Retry(ctx, id, revision, key)
		return sessionResponse(state), err
	})
	return cmd
}
