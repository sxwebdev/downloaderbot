package parser

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/sxwebdev/downloaderbot/internal/config"
	"github.com/sxwebdev/downloaderbot/internal/models"
	"github.com/sxwebdev/downloaderbot/pkg/extractor"
	"github.com/tkcrm/mx/logger"
)

const serviceName = "parser-service"

type Service struct {
	logger logger.Logger
	config *config.Config
	name   string

	registry *extractor.Registry
	enabled  map[models.MediaSource]bool
}

// New creates the parser over the default extractor registry. It fails on a
// name in cfg.EnabledProviders that no extractor has, so a typo in the config
// stops the start instead of silently disabling a provider.
func New(l logger.Logger, cfg *config.Config) (*Service, error) {
	var providers []string
	if cfg != nil {
		providers = cfg.EnabledProviders
	}
	return newService(l, cfg, extractor.GetRegistry(), providers)
}

func newService(l logger.Logger, cfg *config.Config, registry *extractor.Registry, providers []string) (*Service, error) {
	supported := registry.GetSupportedSources()

	enabled := make(map[models.MediaSource]bool, len(providers))
	for _, p := range providers {
		name := models.MediaSource(strings.ToLower(strings.TrimSpace(p)))
		if name == "" {
			continue
		}
		if !slices.Contains(supported, name) {
			names := make([]string, len(supported))
			for i, s := range supported {
				names[i] = string(s)
			}
			slices.Sort(names)
			return nil, fmt.Errorf("unknown provider %q in enabled_providers; known: %s", p, strings.Join(names, ", "))
		}
		enabled[name] = true
	}

	if l != nil {
		l = logger.With(l, "service", serviceName)
	}
	return &Service{
		logger:   l,
		config:   cfg,
		name:     serviceName,
		registry: registry,
		enabled:  enabled,
	}, nil
}

func (s Service) Name() string { return s.name }

func (s *Service) Start(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

func (s Service) Stop(ctx context.Context) error { return nil }
