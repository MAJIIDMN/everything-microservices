package cutover

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// A route that stays by mistake sends the payments to the wrong place, so the command has to say so.
func TestTheRouteIsGoneOrTheCommandFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "payments.yaml")
	there, back := &move{Options: Options{RouteFile: file, Log: io.Discard}}, &move{Options: Options{RouteFile: file, Log: io.Discard}, back: true}
	if err := there.moveRoute(); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time after a command that died
		if err := back.moveRoute(); err != nil {
			t.Error(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(file, "in the way"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := back.moveRoute(); err == nil {
		t.Error("nobody hears that the route is still there")
	}
	if err := (&move{Options: Options{Log: io.Discard}}).moveRoute(); err != nil {
		t.Errorf("without a gateway: %v", err)
	}
}
