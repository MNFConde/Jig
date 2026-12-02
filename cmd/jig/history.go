package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	"jig/session"
)

func historyCommands(open openService, wrap bindAction) *cobra.Command {
	group := &cobra.Command{Use: "session-history", Hidden: true, Args: cobra.NoArgs}
	checkpoints := &cobra.Command{Use: "checkpoints", Args: cobra.NoArgs}
	var sid, checkpoint, directory string
	var revision int64
	checkpoints.Flags().StringVar(&sid, "session", "", "session ID")
	wrap(checkpoints, func(ctx context.Context, _ []string) (response, error) {
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		items, err := svc.Checkpoints(ctx, sid)
		result := response{Status: "ok", Checkpoints: &items}
		if err == nil {
			state, e := svc.Status(ctx, sid)
			if e == nil {
				result = sessionResponse(state)
				result.Checkpoints = &items
			}
		}
		return result, err
	})
	rewind := &cobra.Command{Use: "rewind", Args: cobra.NoArgs}
	rewind.Flags().StringVar(&sid, "session", "", "session ID")
	rewind.Flags().Int64Var(&revision, "revision", -1, "expected session revision")
	rewind.Flags().StringVar(&checkpoint, "checkpoint", "", "checkpoint ID")
	wrap(rewind, func(ctx context.Context, _ []string) (response, error) {
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		if revision < 0 {
			return response{}, fmt.Errorf("%w: --revision is required", session.ErrInvalid)
		}
		state, err := svc.Rewind(ctx, sid, revision, checkpoint)
		return sessionResponse(state), err
	})
	fork := &cobra.Command{Use: "fork", Args: cobra.NoArgs}
	fork.Flags().StringVar(&sid, "session", "", "session ID")
	fork.Flags().Int64Var(&revision, "revision", -1, "expected session revision")
	fork.Flags().StringVar(&checkpoint, "checkpoint", "", "checkpoint ID")
	fork.Flags().StringVar(&directory, "workdir", "", "independent work directory")
	wrap(fork, func(ctx context.Context, _ []string) (response, error) {
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		if revision < 0 {
			return response{}, fmt.Errorf("%w: --revision is required", session.ErrInvalid)
		}
		state, err := svc.Fork(ctx, sid, revision, checkpoint, directory)
		return sessionResponse(state), err
	})
	group.AddCommand(checkpoints, rewind, fork)
	compress := &cobra.Command{Use: "compress", Args: cobra.NoArgs}
	var summary string
	compress.Flags().StringVar(&sid, "session", "", "session ID")
	compress.Flags().Int64Var(&revision, "revision", -1, "expected session revision")
	compress.Flags().StringVar(&summary, "text", "", "caller-provided summary text")
	wrap(compress, func(ctx context.Context, _ []string) (response, error) {
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		if revision < 0 {
			return response{}, fmt.Errorf("%w: --revision is required", session.ErrInvalid)
		}
		state, summaryID, err := svc.Compress(ctx, sid, revision, summary)
		result := sessionResponse(state)
		result.SummaryID = summaryID
		return result, err
	})
	sources := &cobra.Command{Use: "sources", Args: cobra.NoArgs}
	var summaryID string
	sources.Flags().StringVar(&sid, "session", "", "session ID")
	sources.Flags().StringVar(&summaryID, "summary", "", "summary ID")
	wrap(sources, func(ctx context.Context, _ []string) (response, error) {
		svc, err := open(ctx)
		if err != nil {
			return response{}, err
		}
		defer svc.Close()
		state, items, err := svc.Sources(ctx, sid, summaryID)
		result := sessionResponse(state)
		result.Sources = &items
		return result, err
	})
	group.AddCommand(compress, sources)
	return group
}
