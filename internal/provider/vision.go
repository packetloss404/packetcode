package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
)

const (
	MaxImageCount     = 4
	MaxImageBytes     = 4 << 20 // aggregate, before base64 encoding
	MaxImageDimension = 4096
)

// Image holds a local attachment. Only an explicitly enabled wire adapter
// may serialize the bytes. Keep them out of transcripts and debug output.
type Image struct {
	MIMEType string `json:"-"`
	Data     []byte `json:"-"`
}

func (Image) String() string   { return "[image]" }
func (Image) GoString() string { return "[image]" }

// DataURL is for validated images on API endpoints that expect a data URL.
func (i Image) DataURL() string {
	return "data:" + i.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(i.Data)
}

// SupportsVision requires both a capable adapter and a verified model.
// A catalog entry alone says nothing about the adapter's transport.
func SupportsVision(p Provider, model string) bool {
	v, ok := p.(interface{ SupportsVision(string) bool })
	return ok && model != "" && v.SupportsVision(model)
}

func (req ChatRequest) HasImages() bool {
	for _, m := range req.Messages {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

var ErrUnsupportedImages = errors.New("image input is unavailable for this provider or model")

// ValidateImages checks every attachment before either a native token count
// or generation. A nil capability callback always rejects image requests.
func ValidateImages(req ChatRequest, supports func(string) bool) error {
	count, remaining := 0, MaxImageBytes
	for _, m := range req.Messages {
		if len(m.Images) == 0 {
			continue
		}
		if supports == nil || req.Model == "" || !supports(req.Model) {
			return ErrUnsupportedImages
		}
		if m.Role != RoleUser || len(m.Images) > MaxImageCount-count {
			return errors.New("images require a user message and are limited to four per request")
		}
		count += len(m.Images)
		for _, img := range m.Images {
			if len(img.Data) > remaining {
				return errors.New("image input exceeds the 4 MiB budget")
			}
			remaining -= len(img.Data)
			if !img.valid() {
				return errors.New("expected a valid PNG or JPEG up to 4096 pixels per side")
			}
		}
	}
	return nil
}

func (i Image) valid() bool {
	if i.MIMEType != "image/png" && i.MIMEType != "image/jpeg" {
		return false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(i.Data))
	if err != nil || "image/"+format != i.MIMEType || cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > MaxImageDimension || cfg.Height > MaxImageDimension {
		return false
	}
	// A valid header alone does not exclude corrupt or truncated pixel data.
	_, _, err = image.Decode(bytes.NewReader(i.Data))
	return err == nil
}

type imageRequestKey struct{}

// WithImagePrivacy tells HTTP and streaming diagnostics to omit potentially
// reflected image data, even when only a fragment of the input was echoed.
// The context retains only the flag, never a copy of the request.
func WithImagePrivacy(ctx context.Context, req ChatRequest) context.Context {
	if req.HasImages() {
		return context.WithValue(ctx, imageRequestKey{}, true)
	}
	return ctx
}
