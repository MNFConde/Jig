package core

import "slices"

// SessionActionAllowed projects the durable session state and recovery
// options for clients. The store still checks the revision on every write.
func SessionActionAllowed(status string, recovery []string, action string) bool {
	switch status {
	case "completed":
		return false
	case "failed", "pending_confirmation":
		return (action == "retry" || action == "confirm") && slices.Contains(recovery, action)
	default:
		return action == "input" || action == "run"
	}
}
