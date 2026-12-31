package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/packetcode/packetcode/internal/filelock"
)

// foreignProject returns a workspace whose named skills all need approval.
func foreignProject(t *testing.T, names ...string) string {
	t.Helper()
	project := t.TempDir()
	for _, name := range names {
		writeSkill(t, filepath.Join(project, ".claude", "skills"), name, "---\ndescription: d\n---\nbody\n")
	}
	return project
}

func requireEnabled(t *testing.T, project, name string, want bool) {
	t.Helper()
	s, ok := Load(project).Lookup(name)
	if !ok {
		t.Fatalf("%s did not resolve", name)
	}
	if s.Enabled() != want {
		t.Fatalf("%s enabled = %v, want %v", name, s.Enabled(), want)
	}
}

func TestApprove_KeepsAnotherWindowsApproval(t *testing.T) {
	isolate(t)
	project := foreignProject(t, "deploy", "lint")
	first, second := Load(project), Load(project)

	if _, err := first.Approve("deploy"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	next, err := second.Approve("lint")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if s, _ := next.Lookup("deploy"); !s.Enabled() {
		t.Fatal("the second window did not pick up the first one's approval")
	}
	requireEnabled(t, project, "deploy", true)
	requireEnabled(t, project, "lint", true)
}

// The one that matters most: a decision to stop trusting a skill must hold.
func TestApprove_DoesNotRestoreARevokedSkill(t *testing.T) {
	isolate(t)
	project := foreignProject(t, "deploy", "lint")
	first, err := Load(project).Approve("deploy")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	second := Load(project)

	if _, err := first.Revoke("deploy"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := second.Approve("lint"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	requireEnabled(t, project, "deploy", false)
	requireEnabled(t, project, "lint", true)
}

func TestApprove_SimultaneousWindowsLoseNothing(t *testing.T) {
	isolate(t)
	var names []string
	for i := range 12 {
		names = append(names, fmt.Sprintf("skill-%d", i))
	}
	project := foreignProject(t, names...)
	var windows []*Registry
	for range names {
		windows = append(windows, Load(project))
	}
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() { _, errs[i] = windows[i].Approve(name) })
	}
	wg.Wait()
	for i, name := range names {
		if errs[i] != nil {
			t.Fatalf("Approve %s: %v", name, errs[i])
		}
		requireEnabled(t, project, name, true)
	}
}

// A decision reported as failed must not take effect with a later one.
func TestApprove_FailedSaveIsNotAppliedLater(t *testing.T) {
	home := isolate(t)
	project := foreignProject(t, "deploy", "lint")
	reg := Load(project)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(home, approvalsFile)
	if err := os.Mkdir(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Approve("deploy"); err == nil {
		t.Fatal("saving over a directory succeeded")
	}
	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Approve("lint"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	requireEnabled(t, project, "deploy", false)
	requireEnabled(t, project, "lint", true)
}

// Overwriting a store this build cannot read would erase every decision in it.
func TestApprove_DoesNotOverwriteAnUnreadableStore(t *testing.T) {
	for _, content := range []string{"{ not json", `{"version":99,"approvals":[]}`} {
		home := isolate(t)
		project := foreignProject(t, "deploy")
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		store := filepath.Join(home, approvalsFile)
		if err := os.WriteFile(store, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		reg := Load(project)
		_, err := reg.Approve("deploy")
		if err == nil || !strings.Contains(err.Error(), store) {
			t.Fatalf("Approve error = %v, want one naming %s", err, store)
		}
		if _, err := reg.Revoke("deploy"); err == nil {
			t.Fatal("Revoke overwrote an unreadable store")
		}
		if data, err := os.ReadFile(store); err != nil || string(data) != content {
			t.Fatalf("store = %q, %v", data, err)
		}
	}
}

func TestApprove_ReportsABusyStore(t *testing.T) {
	home := isolate(t)
	project := foreignProject(t, "deploy")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	reg := Load(project)
	held, err := filelock.Acquire(filepath.Join(home, approvalsFile), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Approve("deploy"); err == nil {
		t.Fatal("approved while another window held the store")
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	requireEnabled(t, project, "deploy", false)
	if _, err := reg.Approve("deploy"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	requireEnabled(t, project, "deploy", true)
}
