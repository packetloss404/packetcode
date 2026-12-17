package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// Staging snapshots decoded pixels at the user's request. Files are never
// reopened on send, delayed preflight, or automatic compaction.
type imageDraft struct {
	input  agent.ImageTurn
	labels []string
}

func (opt turnOptions) imageParts() []provider.Image {
	if opt.images == nil {
		return nil
	}
	return opt.images.Images
}

func (a *App) validImageTurn(input *agent.ImageTurn) bool {
	if input == nil {
		return true
	}
	cur := a.deps.Sessions.Current()
	p, model := a.deps.Registry.Active()
	if cur != nil && cur.ComputerID == "" && !a.deps.RemoteWorkspace && a.deps.ComputerID == "" && input.Matches(p, model, cur.ID) {
		return true
	}
	a.conversation.AppendSystem("Image destination changed or unavailable. Clear the draft with /image clear and stage it again.")
	return false
}

const imageHelp = "Use /image <local PNG or JPEG path>, /image drop <n>, /image clear or /image send <prompt>."

func (a *App) handleImage(raw string) (tea.Model, tea.Cmd) {
	d := &a.images
	say := func(s string) (tea.Model, tea.Cmd) {
		a.conversation.AppendSystem(s)
		return a, nil
	}
	if a.reading != nil {
		return say("Finish the current local operation first, or press Ctrl+C to cancel it.")
	}
	verb, tail := raw, ""
	if i := strings.IndexFunc(raw, unicode.IsSpace); i >= 0 {
		verb, tail = raw[:i], strings.TrimSpace(raw[i:])
	}
	switch verb {
	case "", "list":
		if len(d.labels) == 0 {
			return say("No images staged. " + imageHelp)
		}
		return say(d.summary())
	case "clear":
		if tail != "" {
			return say(imageHelp)
		}
		*d = imageDraft{}
		return say("Image draft cleared.")
	case "drop":
		n, err := strconv.Atoi(tail)
		if err != nil || n < 1 || n > len(d.labels) {
			return say("Choose an image number from /image.")
		}
		d.input.Images = slices.Delete(d.input.Images, n-1, n)
		d.labels = slices.Delete(d.labels, n-1, n)
		if len(d.labels) == 0 {
			*d = imageDraft{}
			return say("Image draft cleared.")
		}
		return say(d.summary())
	}
	if a.streaming || a.worktreeBusy || a.catalogSwitch != nil || a.fork != nil || a.goal.running() || len(a.loops) > 0 || len(a.queuedInputs) > 0 {
		return say("Finish active work, loops and queued prompts before attaching images.")
	}
	cur := a.deps.Sessions.Current()
	if cur == nil || cur.ComputerID != "" || a.deps.ComputerID != "" || a.deps.RemoteWorkspace {
		return say("Images require a local chat and a project-relative filename.")
	}
	if len(d.labels) > 0 && !a.validImageTurn(&d.input) {
		return a, nil
	}
	if verb == "send" {
		if tail == "" || len(d.labels) == 0 {
			return say(imageHelp)
		}
		input := d.input
		*d = imageDraft{}
		return a.startTurnWith(turnOptions{
			text: tail, display: fmt.Sprintf("[attached %d %s] %s", len(input.Images), plural(len(input.Images), "image", "images"), tail),
			emitUser: true, images: &input,
		})
	}
	p, model := a.deps.Registry.Active()
	if !provider.SupportsVision(p, model) {
		return say("Image input is unverified for this model. Select a supported vision model with /model.")
	}
	if len(d.labels) >= provider.MaxImageCount {
		return say("Up to four images per turn. Use /image drop <n> to make room.")
	}
	if verb == "add" {
		raw = tail
	}
	if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] == raw[0] {
		raw = raw[1 : len(raw)-1]
	}
	if raw == "" {
		return say(imageHelp)
	}
	batch := agent.ImageTurn{Provider: p, Model: model, Session: cur.ID, Images: d.input.Images}
	root := a.deps.WorkingDir
	var part provider.Image
	return a.startLocalRead("Reading image", func(ctx context.Context) (string, error) {
		var label string
		var err error
		part, label, err = readWorkspaceImage(ctx, root, raw)
		return label, err
	}, func(label string) {
		if !a.validImageTurn(&batch) {
			return
		}
		total := len(part.Data)
		for _, img := range batch.Images {
			total += len(img.Data)
		}
		if total > provider.MaxImageBytes {
			a.conversation.AppendSystem("Combined image size exceeds 4 MiB. Remove an image or use a smaller file.")
			return
		}
		batch.Images = append(batch.Images, part)
		d.input = batch
		d.labels = append(d.labels, a.deps.Config.OutputFilter().Text(label))
		a.conversation.AppendSystem(d.summary())
	})
}

func (d imageDraft) summary() string {
	var out strings.Builder
	fmt.Fprintf(&out, "Staged locally for %s/%s\n", d.input.Provider.Slug(), d.input.Model)
	for i, label := range d.labels {
		fmt.Fprintf(&out, "%d. %s\n", i+1, label)
	}
	out.WriteString("Check for visible secrets. Only /image send <prompt> shares these pixels with the provider. /image clear discards them.")
	return terminaltext.Clean(out.String())
}

func readWorkspaceImage(ctx context.Context, dir, name string) (provider.Image, string, error) {
	fail := func(reason string) (provider.Image, string, error) {
		return provider.Image{}, "", errors.New("image: " + reason)
	}
	const unsafePath = "choose a regular PNG or JPEG inside this project without symlinks or hidden directories"
	if !filepath.IsLocal(name) || strings.Contains(name, ":") || strings.ContainsFunc(name, unicode.IsControl) || tools.IsSecretFilePath(name) {
		return fail(unsafePath)
	}
	path := filepath.Clean(name)
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
		return fail(unsafePath)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fail(unsafePath)
	}
	defer root.Close()
	var info os.FileInfo
	prefix := ""
	for _, component := range strings.Split(path, string(filepath.Separator)) {
		if strings.HasPrefix(component, ".") {
			return fail(unsafePath)
		}
		prefix = filepath.Join(prefix, component)
		info, err = root.Lstat(prefix)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return fail(unsafePath)
		}
	}
	if !info.Mode().IsRegular() {
		return fail(unsafePath)
	}
	if info.Size() > provider.MaxImageBytes {
		return fail("source file exceeds 4 MiB")
	}
	f, err := root.Open(path)
	if err != nil {
		return fail(unsafePath)
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return fail(unsafePath)
	}
	data, err := io.ReadAll(io.LimitReader(f, provider.MaxImageBytes+1))
	if err != nil || len(data) > provider.MaxImageBytes || ctx.Err() != nil {
		return fail("could not read a file within 4 MiB")
	}
	size, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || (ext == ".png") != (format == "png") ||
		size.Width < 1 || size.Height < 1 || size.Width > provider.MaxImageDimension || size.Height > provider.MaxImageDimension {
		return fail("expected a PNG or JPEG matching the extension, up to 4096 pixels per side")
	}
	pixels, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || ctx.Err() != nil {
		return fail("image could not be decoded")
	}
	// Re-encode from pixels. EXIF, location data, comments and trailing
	// bytes in the original file have no place in a model request.
	var buf bytes.Buffer
	if format == "png" {
		err = png.Encode(&buf, pixels)
	} else {
		err = jpeg.Encode(&buf, pixels, &jpeg.Options{Quality: 93})
	}
	if err != nil || buf.Len() > provider.MaxImageBytes {
		return fail("re-encoded image exceeds 4 MiB or could not be encoded")
	}
	return provider.Image{MIMEType: "image/" + format, Data: buf.Bytes()},
		fmt.Sprintf("%q · %d×%d · %d bytes", path, size.Width, size.Height, buf.Len()), nil
}
