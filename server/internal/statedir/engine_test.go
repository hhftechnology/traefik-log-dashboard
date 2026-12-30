//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package statedir

import (
	"errors"
	"strings"
	"testing"
)

// TestHoldEngineOnePerState (T21.4): a second dashboard on the same SQLite
// state gets ErrEngineInUse, with a message that says what to do, until
// the first releases the lock; the service lock is still shared, so a
// backup beside the running dashboard is not affected.
func TestHoldEngineOnePerState(t *testing.T) {
	st, err := openCfg(t, loadConfig(t, map[string]string{"DATA_DIR": t.TempDir()}))
	if err != nil {
		t.Fatal(err)
	}
	release, err := HoldEngine(st)
	if err != nil {
		t.Fatalf("first hold: %v", err)
	}
	if _, err := HoldEngine(st); !errors.Is(err, ErrEngineInUse) {
		t.Fatalf("second hold = %v, want ErrEngineInUse", err)
	}
	if !strings.Contains(ErrEngineInUse.Error(), "one dashboard per state directory") {
		t.Fatalf("message %q does not say what is wrong", ErrEngineInUse)
	}
	svc, err := HoldService(t.Context(), st, 0)
	if err != nil {
		t.Fatalf("service lock beside the engine lock: %v", err)
	}
	svc()
	release()
	again, err := HoldEngine(st)
	if err != nil {
		t.Fatalf("hold after release: %v", err)
	}
	again()
}
