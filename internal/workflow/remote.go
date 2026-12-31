package workflow

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/packetcode/packetcode/internal/computers"
)

const (
	remoteWorkflowDir   = ".packetcode/workflows"
	remotePrefix        = "remote/"
	maxRemoteSpecs      = 32
	maxRemoteSpecBytes  = 64 << 10
	maxRemoteTotalBytes = 512 << 10
)

var remoteFilename = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}\.toml$`)

// RemoteSource only permits discovery through the active, confined backend.
type RemoteSource interface {
	ComputerID() string
	Root() string
	ReadDir(context.Context, string) ([]computers.FileEntry, error)
	ReadFile(context.Context, string) ([]byte, error)
}

// DiscoverRemote builds a new snapshot off the UI thread. A failed refresh
// publishes nothing. Remote files cannot shadow trusted controller workflows.
func DiscoverRemote(ctx context.Context, src RemoteSource) (*Loader, error) {
	files, err := src.ReadDir(ctx, remoteWorkflowDir)
	if err != nil {
		return nil, errors.New("cannot list remote .packetcode/workflows")
	}
	loader := NewRemoteLoader()
	loader.remote = map[string][]byte{}
	total := 0
	for _, file := range files {
		if !remoteFilename.MatchString(file.Name) || file.IsDir || !file.Mode.IsRegular() {
			continue
		}
		if len(loader.remote) >= maxRemoteSpecs || file.Size < 0 || file.Size > maxRemoteSpecBytes || int64(total)+file.Size > maxRemoteTotalBytes {
			return nil, errors.New("remote workflow limit exceeded (32 files, 64 KiB each, 512 KiB total)")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := src.ReadFile(ctx, path.Join(remoteWorkflowDir, file.Name))
		if err != nil || len(data) > maxRemoteSpecBytes || total+len(data) > maxRemoteTotalBytes {
			return nil, fmt.Errorf("cannot read %s within remote workflow limits", file.Name)
		}
		name := remotePrefix + strings.TrimSuffix(file.Name, ".toml")
		loader.remote[name] = data
		total += len(data)
	}
	return loader, ctx.Err()
}

func (l *Loader) RemoteNames() []string {
	var names []string
	for name := range l.remote {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (l *Loader) loadRemote(name string) (Workflow, error) {
	data, ok := l.remote[name]
	if !ok {
		return Workflow{}, errors.New("remote workflow unavailable, use /workflows discover in the SSH session")
	}
	wf, err := parseWorkflow(name+".toml", string(data))
	if err != nil {
		// A server controls both TOML content and parse errors.
		return Workflow{}, fmt.Errorf("invalid remote workflow %q, check its version, fields and templates", name)
	}
	wf.Name = name
	// Every remote project spec must pass through a preview and a local
	// user decision, including one that has no declared stages.
	if wf.Stages == nil {
		stage := Stage{Name: "Review remote workflow"}
		for _, ph := range wf.Phases {
			stage.Phases = append(stage.Phases, ph.Name)
		}
		wf.Stages = []Stage{stage}
		if err := validateStages(wf); err != nil {
			return Workflow{}, errors.New("remote workflows require unique named phases and cannot continue on error")
		}
	}
	return wf, nil
}
