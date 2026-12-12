package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/feenlace/mcp-1c/internal/config"
	"github.com/feenlace/mcp-1c/internal/configure"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var errMarketplaceProfile = errors.New("Сохранённое подключение 1С недоступно. Попросите «Открой настройки 1С», исправьте подключение и сохраните его")
var errMarketplaceEntry = errors.New("Сохраните подключение с включённым использованием в плагинах во вкладке из этого чата. При необходимости снова попросите «Открой настройки 1С»")

type marketplaceSnapshot struct {
	client *onec.Client
	err    error
	source configure.MarketplaceSource
}

type marketplace struct {
	ctx      context.Context
	cancel   context.CancelFunc
	version  string
	defaults config.Config
	explicit bool
	cliEPF   bool
	live     atomic.Pointer[marketplaceSnapshot]

	mu      sync.Mutex
	entryID string
	editors sync.WaitGroup
}

func newMarketplace(ctx context.Context, version string, cfg config.Config, legacy *onec.Client, explicit, cliEPF bool) *marketplace {
	ctx, cancel := context.WithCancel(ctx)
	m := &marketplace{ctx: ctx, cancel: cancel, version: version, defaults: cfg, explicit: explicit, cliEPF: cliEPF}
	snapshot := &marketplaceSnapshot{client: legacy, source: configure.MarketplaceSource{Kind: "legacy"}}
	if explicit {
		snapshot.source.Kind = "explicit"
	} else {
		p, _, err := readMarketplace(ctx)
		switch {
		case err != nil:
			snapshot = unavailableMarketplaceSnapshot()
		case p.UseInMarketplace:
			snapshot = m.profileSnapshot(p)
		}
	}
	m.live.Store(snapshot)
	return m
}

func readMarketplace(ctx context.Context) (profile.Connection, string, error) {
	store, err := profile.Open(ctx, false)
	if errors.Is(err, profile.ErrMissing) {
		return profile.Defaults(), "", nil
	}
	if err != nil {
		return profile.Connection{}, "", err
	}
	defer store.Close()
	return store.ReadMarketplace(ctx)
}

func unavailableMarketplaceSnapshot() *marketplaceSnapshot {
	return &marketplaceSnapshot{err: errMarketplaceProfile, source: configure.MarketplaceSource{Kind: "unavailable"}}
}

func (m *marketplace) profileSnapshot(p profile.Connection) *marketplaceSnapshot {
	cfg := m.defaults
	if p.Revision <= 0 || applySelectedProfile(&cfg, p, false) != nil {
		return unavailableMarketplaceSnapshot()
	}
	client := onec.NewClient(cfg.BaseURL, cfg.User, cfg.Password,
		onec.WithMaxResponseSize(cfg.MaxResponseSizeMiB), onec.WithRequestTimeout(cfg.RequestTimeout), onec.WithPublicationScope())
	name := client.SafePublicationText(p.Name)
	if name == "" || len(name) > 480 {
		name = "Сохранённое подключение 1С"
	}
	return &marketplaceSnapshot{client: client, source: configure.MarketplaceSource{Kind: "profile", Name: name, Revision: p.Revision}}
}

func (m *marketplace) client() (*onec.Client, error) {
	snapshot := m.live.Load()
	return snapshot.client, snapshot.err
}

func (m *marketplace) close() {
	m.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.editors.Wait()
}

func (m *marketplace) register(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "open_1c_settings", Description: "Открывает защищённые настройки 1С в системном браузере на компьютере локального клиента. Вызывайте только по явной просьбе пользователя открыть настройки."}, m.open)
	mcp.AddTool(s, &mcp.Tool{Name: "apply_1c_settings", Description: "Применяет настройки 1С, сохранённые во вкладке, открытой из этого чата, к текущему локальному сеансу. Вызывайте только по явной просьбе применить сохранённые настройки."}, m.apply)
}

func (m *marketplace) open(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return nil, nil, err
	}
	m.entryID = rand.Text()
	opened := make(chan error, 1)
	m.editors.Add(1)
	source := m.live.Load().source
	go func(entry string) {
		defer m.editors.Done()
		if m.cliEPF {
			configure.RunMarketplaceWithCLIEPF(m.ctx, ctx, m.version, entry, source, req.Session.InitializeParams(), func(err error) { opened <- err })
			return
		}
		opened <- configure.OpenMarketplace(ctx, entry, source, req.Session.InitializeParams())
	}(m.entryID)
	select {
	case err := <-opened:
		if err != nil {
			return nil, nil, err
		}
		return marketplaceMessage("Запрос на открытие настроек 1С передан системному браузеру. Проверьте вкладки браузера"), nil, nil
	case <-ctx.Done():
		return nil, nil, errors.New("Результат открытия браузера не получен. Проверьте вкладки и при необходимости повторите просьбу в локальном чате")
	case <-m.ctx.Done():
		return nil, nil, m.ctx.Err()
	}
}

func (m *marketplace) apply(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.explicit {
		return nil, nil, errors.New("У этого сеанса уже явно задано подключение или учётные данные 1С. Сеанс использует эту настройку")
	}
	p, entry, err := readMarketplace(ctx)
	if err != nil {
		m.live.Store(unavailableMarketplaceSnapshot())
		return nil, nil, errMarketplaceProfile
	}
	if !p.UseInMarketplace || m.entryID == "" || entry != m.entryID {
		return nil, nil, errMarketplaceEntry
	}
	snapshot := m.profileSnapshot(p)
	m.live.Store(snapshot)
	if snapshot.err != nil {
		return nil, nil, snapshot.err
	}
	return marketplaceMessage(fmt.Sprintf("Применено подключение «%s», ревизия %d", snapshot.source.Name, snapshot.source.Revision)), nil, nil
}

func marketplaceMessage(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}
