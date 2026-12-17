package jobs

import (
	"testing"
	"time"
)

func TestCancellationPendingThroughLateActivity(t *testing.T) {
	for _, request := range []CancelRequest{CancelRequestUser, CancelRequestShutdown} {
		m := &Manager{}
		j := &Job{State: StateRunning, CancelRequest: request}
		m.stampSnapshotLocked(j, time.Now(), "cancelling", "stop requested", false, false)
		m.stampSnapshotLocked(j, time.Now(), "streaming", "late activity", true, true)
		if snapshotOf(j).DisplayState() != "cancelling" || j.LastMessage != "stop requested" || j.NeedsInput || j.NeedsApproval {
			t.Fatalf("%s lost stop state: activity %q message %q", request, j.LastActivity, j.LastMessage)
		}
		j.State = StateCompleted
		m.stampSnapshotLocked(j, time.Now(), "ready for review", "already completed", false, false)
		if snapshotOf(j).DisplayState() != "completed" || j.LastActivity != "ready for review" || j.LastMessage != "already completed" {
			t.Fatalf("%s lost terminal outcome", request)
		}
	}
}
