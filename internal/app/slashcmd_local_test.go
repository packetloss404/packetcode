package app

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

type visionFixture struct{ *preflightProvider }

func (*visionFixture) SupportsVision(model string) bool { return model == "hang-model" }

func imageRig(t *testing.T) (*testAppRig, *visionFixture) {
	t.Helper()
	r := newTestApp(t)
	p := &visionFixture{&preflightProvider{fakeProvider: r.prov, generated: make(chan provider.ChatRequest, 5)}}
	wireAgent(r, p)
	return r, p
}

func testPicture(t *testing.T, dir, name string) string {
	t.Helper()
	pixels := image.NewRGBA(image.Rect(0, 0, 16, 16))
	pixels.Set(3, 4, color.RGBA{R: 182, A: 255})
	var b bytes.Buffer
	if filepath.Ext(name) == ".jpg" {
		require.NoError(t, jpeg.Encode(&b, pixels, nil))
	} else {
		require.NoError(t, png.Encode(&b, pixels))
	}
	b.WriteString("trailing-private-metadata")
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, b.Bytes(), 0600))
	return path
}

func submitLocal(t *testing.T, a *App, line string) {
	t.Helper()
	_, cmd := a.updateInner(input.SubmitMsg{Text: line})
	if a.streaming {
		require.NotNil(t, cmd)
		newDrainPump(t, a, cmd).RunUntil(10*time.Second, func() bool { return !a.streaming })
		require.False(t, a.streaming)
	}
}

func TestImageTurnIsExplicitAndTransient(t *testing.T) {
	r, p := imageRig(t)
	a := r.app
	p.supportsTools = true
	p.turns = [][]provider.StreamEvent{
		planResponse("plain"),
		{
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{ID: "call", Name: "unknown"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{ArgumentsDelta: "{}"}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{}},
			{Type: provider.EventDone},
		},
		planResponse("image answer"), planResponse("later"),
	}
	path := testPicture(t, r.tmp, "private shot.png")
	testPicture(t, r.tmp, "photo.jpg")
	send := func(line string) { submitLocal(t, a, line) }
	send(`/image "private shot.png"`)
	send("/image photo.jpg")
	send("/image")
	require.Len(t, a.images.input.Images, 2)
	require.Empty(t, r.sessions.Current().Messages)
	require.Empty(t, p.generated)
	require.Empty(t, a.promptHistory)
	require.NoError(t, os.Remove(path))
	send("plain question")
	require.False(t, (<-p.generated).HasImages())
	send("/image send Compare both")
	require.Len(t, p.generated, 2)
	first := <-p.generated
	follow := <-p.generated
	parts := first.Messages[len(first.Messages)-1].Images
	require.Len(t, parts, 2)
	require.Equal(t, "image/png", parts[0].MIMEType)
	require.Equal(t, "image/jpeg", parts[1].MIMEType)
	require.NotContains(t, string(parts[0].Data), "trailing-private-metadata")
	require.Equal(t, parts, follow.Messages[len(first.Messages)-1].Images)
	require.Empty(t, a.images.labels)
	send("another question")
	require.False(t, (<-p.generated).HasImages())
	s := r.sessions.Current()
	for _, m := range s.Messages {
		require.Empty(t, m.Images)
	}
	data, err := os.ReadFile(filepath.Join(r.tmp, "sessions", s.ID+".json"))
	require.NoError(t, err)
	require.NotContains(t, string(data), "private shot.png")
	require.NotContains(t, string(data), base64.StdEncoding.EncodeToString(parts[0].Data))
	require.Contains(t, string(data), "Compare both")
}

func TestImageDestinationAndCancellation(t *testing.T) {
	r, p := imageRig(t)
	a := r.app
	testPicture(t, r.tmp, "screen.png")
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/image screen.png"})
	a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	newDrainPump(t, a, cmd).RunUntil(3*time.Second, func() bool { return !a.streaming })
	require.Empty(t, a.images.labels)
	for _, line := range []string{"/loop 1m /image screen.png", "/loop 1m /image send inspect"} {
		submitLocal(t, a, line)
		require.Empty(t, a.loops)
	}
	submitLocal(t, a, "/image screen.png")
	submitLocal(t, a, "/image screen.png")
	submitLocal(t, a, "/image drop 1")
	require.Len(t, a.images.labels, 1)
	require.NoError(t, r.reg.SetActive(p.Slug(), "unverified"))
	submitLocal(t, a, "/image send inspect")
	require.Empty(t, p.generated)
	submitLocal(t, a, "/image clear")
	submitLocal(t, a, "/image screen.png")
	require.Empty(t, a.images.labels)
	require.NoError(t, r.reg.SetActive(p.Slug(), "hang-model"))
	a.deps.RemoteWorkspace = true
	submitLocal(t, a, "/image screen.png")
	require.Empty(t, a.images.labels)
	a.deps.RemoteWorkspace = false
	submitLocal(t, a, "/image screen.png")
	submitLocal(t, a, "/new")
	require.Empty(t, a.images.labels)
	require.Empty(t, p.generated)
}

func TestImagePickerAndModelSwitch(t *testing.T) {
	r, p := imageRig(t)
	items := modelItems([]provider.Model{{ID: "hang-model"}, {ID: "unknown"}}, "", p)
	require.Contains(t, items[0].Detail, "/image")
	require.NotContains(t, items[1].Detail, "/image")
	testPicture(t, r.tmp, "screen.png")
	submitLocal(t, r.app, "/image screen.png")
	require.Len(t, r.app.images.labels, 1)
	require.NoError(t, r.app.activateSelection(p, "unknown", false, true))
	require.Empty(t, r.app.images.labels)
	require.Empty(t, p.generated)
}

func TestImageAdmission(t *testing.T) {
	dir := t.TempDir()
	testPicture(t, dir, ".env.png")
	p := testPicture(t, dir, "valid.png")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bad.png"), []byte("plaintext"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "big.png"), make([]byte, provider.MaxImageBytes+1), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "folder.png"), 0700))
	for _, name := range []string{"../valid.png", p, ".env.png", "bad.png", "big.png", "folder.png", "https://example.com/a.png", "valid.png:stream.png"} {
		_, _, err := readWorkspaceImage(t.Context(), dir, name)
		require.Error(t, err, name)
	}
	if os.Symlink(p, filepath.Join(dir, "link.png")) == nil {
		_, _, err := readWorkspaceImage(t.Context(), dir, "link.png")
		require.Error(t, err)
	}
}

func TestImagePreflightAndDeferredTurn(t *testing.T) {
	r, count := preflightRig(t)
	p := &visionFixture{count}
	a := r.app
	wireAgent(r, p)
	testPicture(t, r.tmp, "screen.png")
	submitLocal(t, a, "/image screen.png")
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/image send inspect"})
	msg := preflightReply(t, cmd)
	req := <-p.counted
	require.True(t, req.HasImages())
	cm := agent.NewContextManager(80)
	require.Greater(t, cm.EstimateTokens(req.Messages), 256)
	_, cmd = a.Update(msg)
	newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
	require.Len(t, p.generated, 1)
	gen := <-p.generated
	require.Equal(t, req.Messages, gen.Messages)
	input := &agent.ImageTurn{Session: r.sessions.Current().ID, Model: "hang-model", Provider: p, Images: req.Messages[len(req.Messages)-1].Images}
	a.enqueueTurn(turnOptions{text: "deferred", images: input}, true)
	submitLocal(t, a, "/queue take 1")
	require.Len(t, a.queuedInputs, 1)
	require.NoError(t, r.reg.SetActive(p.Slug(), "another"))
	a.startNextQueuedInput()
	require.False(t, a.streaming)
	require.Empty(t, p.generated)
}

func TestLocalMapIsPrivateBoundedAndCancellable(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "main.go"), []byte("package main\nfunc Entrypoint() {}\n"), 0600))
	submitLocal(t, a, "/map 1")
	convContains(t, a, "128")
	submitLocal(t, a, "/map 512")
	convContains(t, a, "Entrypoint")
	require.Empty(t, r.sessions.Current().Messages)
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/map"})
	a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
	convContains(t, a, "Local operation cancelled")
	a.deps.RemoteWorkspace = true
	submitLocal(t, a, "/map")
	convContains(t, a, "requires a local workspace")
	require.Empty(t, r.sessions.Current().Messages)
}
