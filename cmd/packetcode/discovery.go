package main

import (
	"context"
	"errors"

	"github.com/packetcode/packetcode/internal/app"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/discover"
	"github.com/packetcode/packetcode/internal/provider"
)

// Keep factory enumeration and doctor offline. Only an opted-in frontend
// listing local models or starting a matching session may run this probe.
type lmStudioProbe func(context.Context) (*discover.LMStudioProvider, error)

func registerLMStudio(ctx context.Context, cfg *config.Config, factories app.FactoryMap, probe lmStudioProbe) (*discover.LMStudioProvider, error) {
	if !cfg.DiscoversLMStudio() || factories[discover.LMStudioSlug] != nil {
		return nil, nil
	}
	if probe == nil {
		probe = discover.LMStudio
	}
	p, err := probe(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if p == nil || p.DefaultModelID() == "" {
		return nil, errors.New("load a text model in LM Studio and try again")
	}
	factories[discover.LMStudioSlug] = func(string) provider.Provider { return p }
	return p, nil
}
