package signaling

import "time"

// SetClientPingInterval overrides how often clients ping and returns the undo.
func SetClientPingInterval(d time.Duration) func() {
	old := clientPingInterval
	clientPingInterval = d
	return func() { clientPingInterval = old }
}
