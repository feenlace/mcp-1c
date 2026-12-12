package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/feenlace/mcp-1c/internal/config"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/onec"
)

func loadSelectedProfile(ctx context.Context, selected string, cfg *config.Config, explicitBase, explicitDirectory bool) error {
	var store *profile.Store
	var err error
	if explicitDirectory {
		store, err = profile.OpenReadOnlyDirectory(ctx, selected)
		if err != nil {
			return fmt.Errorf("%w. Откройте настройки и подготовьте запись stdio заново", err)
		}
	} else {
		if selected != profile.Name {
			return errors.New("Доступен профиль default. Для настройки откройте mcp-1c configure")
		}
		store, err = profile.Open(ctx, false)
		if err != nil {
			return profileStartupError(err)
		}
	}
	defer store.Close()
	saved, err := store.Read(ctx)
	if err != nil {
		return profileStartupError(err)
	}
	return applySelectedProfile(cfg, saved, explicitBase)
}

func applySelectedProfile(cfg *config.Config, saved profile.Connection, explicitBase bool) error {
	if !explicitBase {
		cfg.BaseURL = saved.Base
	}
	target, err := onec.ExplicitPublicationURL(cfg.BaseURL)
	if err != nil {
		return err
	}
	savedTarget, err := onec.PublicationURL(saved.Base)
	if err != nil {
		return err
	}
	if target.User == nil && onec.SamePublication(target, savedTarget) {
		if cfg.User == "" {
			cfg.User = saved.User
		}
		if cfg.Password == "" && cfg.User == saved.User {
			cfg.Password = saved.Password
		}
	}
	cfg.BaseURL = target.String()
	if !cfg.RequestTimeoutExplicit {
		cfg.RequestTimeout = time.Duration(saved.TimeoutSeconds) * time.Second
	}
	if !cfg.MaxResponseSizeExplicit {
		cfg.MaxResponseSizeMiB = saved.MaxResponseMiB
	}
	return nil
}

func profileStartupError(err error) error {
	if errors.Is(err, profile.ErrMissing) {
		return err
	}
	return fmt.Errorf("%w. Настройки открываются командой mcp-1c configure", err)
}
