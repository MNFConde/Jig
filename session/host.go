package session

import "context"

// Older engines reject this schema before they can claim a hosted session.
const hostSchema = 11001

// OpenHosted creates a dedicated store or verifies its immutable binding.
func OpenHosted(ctx context.Context, path, binding string) (*Store, error) {
	if ctx == nil || binding == "" {
		return nil, ErrInvalid
	}
	return openDatabase(ctx, path, binding)
}
