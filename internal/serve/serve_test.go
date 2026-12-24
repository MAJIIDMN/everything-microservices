package serve

import "testing"

// Zero means no limit, and a client that reads or writes one byte a minute would hold its connection.
func TestEveryTimeoutIsSet(t *testing.T) {
	server := newServer(nil)
	if server.ReadHeaderTimeout == 0 || server.ReadTimeout == 0 || server.WriteTimeout <= server.ReadTimeout || server.IdleTimeout == 0 {
		t.Errorf("a timeout is missing or too short: %+v", server)
	}
}
