package remote

import (
	"errors"
	"fmt"
	"net"
	"testing"
)

// A worker's final stop is what the supervisor must not restart: a refusal, a removal, an update it must take, or no
// credential to resume. A network error is the one a restart can fix.
func TestStopsForGoodIsOnlyForAFinalStop(t *testing.T) {
	final := map[string]error{
		"removed":        removedFrom(wireErrorWith("worker_removed", "This worker was removed by the server.")),
		"denied":         &ErrJoinRefused{Message: "The person denied this join.", Code: "join_denied"},
		"refused token":  &ErrJoinRefused{Message: "This worker was removed, or its token is no longer valid.", Code: "worker_token"},
		"update needed":  &ErrUpdateRequired{Message: "Update this worker to 1.4."},
		"not joined":     ErrNotJoined,
		"wrapped denial": fmt.Errorf("join: %w", &ErrJoinRefused{Message: "denied", Code: "join_denied"}),
	}
	for name, err := range final {
		if !StopsForGood(err) {
			t.Errorf("%s: StopsForGood = false; a supervisor would restart it into the same answer", name)
		}
	}
	transient := map[string]error{
		"network":     &net.OpError{Op: "dial", Err: errors.New("connection refused")},
		"plain error": errors.New("the work folder could not be made"),
		"nil":         nil,
	}
	for name, err := range transient {
		if StopsForGood(err) {
			t.Errorf("%s: StopsForGood = true; a restart can fix this", name)
		}
	}
}

func wireErrorWith(code, message string) wireError {
	var we wireError
	we.Error.Code = code
	we.Error.Message = message
	return we
}
