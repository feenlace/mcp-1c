package configure

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/feenlace/mcp-1c/epf"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/onec"
)

const sourceHTTP = "http"
const sourceEPF = "epf"

var errEPFUnavailable = errors.New("EPF недоступен. Повторите запуск в настройках")
var errEPFFilePairing = errors.New("В файле нет действующего кода EPF. Повторите запуск с сохранёнными параметрами")
var errCLIUsesEPF = errors.New("В этом сеансе EPF уже запущена из командной строки. Для настройки отдельного подключения запустите mcp-1c configure")
var errServiceUnavailable = errors.New("Служба MCP недоступна. Повторите запуск в настройках")

type guiBridge struct {
	bridge   *epf.Bridge
	client   *onec.Client
	port     int
	fileCode bool
	stop     func()
}

func (b *guiBridge) ready(status epf.PairingStatus) bool {
	return b != nil && status.Ready && (!b.fileCode || status.Paired || !status.ExpiresAt.IsZero())
}

func (s *service) prepareBridge(options profile.EPFOptions) (*guiBridge, error) {
	if s.cliEPF {
		return nil, errCLIUsesEPF
	}
	limit := time.Duration(options.TimeoutSeconds) * time.Second
	var bridge *epf.Bridge
	var stop func()
	endpoint, port := "epf://local", 0
	fileCode := options.Mode == profile.EPFFile
	if fileCode {
		connection, err := expertEPFConnection(options)
		if err != nil {
			return nil, err
		}
		endpoint, port = connection.Endpoint, options.Port
		bridge, err = epf.NewConnection(connection, nil)
		if err != nil {
			return nil, errEPFCodeFile
		}
		if !bridge.OwnsEndpoint(endpoint) {
			bridge.Close()
			return nil, errEPFUnavailable
		}
		bridge.SetDefaultWaitLimit(limit)
		stop, err = bridge.Start(connection.Listen)
		if err != nil {
			return nil, errEPFPort
		}
	} else {
		local, address, finish, err := epf.StartLocalWithWaitLimit(limit)
		if err != nil {
			return nil, errEPFUnavailable
		}
		bridge, stop, port = local, finish, address.Port
		if !bridge.OwnsEndpoint(endpoint) {
			stop()
			return nil, errEPFUnavailable
		}
	}
	timeout := onec.WithTransportManagedTimeout()
	if limit > 0 {
		timeout = onec.WithRequestTimeout(limit)
	}
	client := onec.NewClient(endpoint, "", "", timeout, onec.WithMaxResponseSize(options.MaxResponseMiB))
	client.HTTPClient.Transport = bridge
	return &guiBridge{bridge: bridge, client: client, port: port, fileCode: fileCode, stop: stop}, nil
}

func (s *service) closeBridge() {
	if s.epf != nil {
		s.epf.stop()
		s.epf = nil
	}
}

func (s *service) setSource(source string) {
	if s.source != source {
		s.source = source
		if s.serve != nil && source != "" {
			transport := source
			if source == sourceOffline {
				transport = "dump"
			}
			s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceSourceApply, Outcome: profile.ServiceOK, Transport: transport})
		}
		s.fenceLiveCalls()
		s.closeBridge()
		s.epfIssue = ""
	}
}

// Caller holds mu while changing the source or retiring its pairing.
func (s *service) fenceLiveCalls() {
	s.selection++
	for call, cancel := range s.liveCalls {
		cancel()
		delete(s.liveCalls, call)
	}
}

func (s *service) restoreBridge(owner bool) {
	if s.source != sourceEPF || s.epf != nil && s.epf.ready(s.epf.bridge.PairingStatus()) {
		return
	}
	if !s.mayStartEPFLocked(owner) {
		return
	}
	s.closeBridge()
	bridge, err := s.prepareBridge(s.epfOptions)
	if err != nil {
		s.epfIssue = err.Error()
		s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceSourceApply, Outcome: profile.ServiceFailed, Transport: "epf"})
		return
	}
	s.epf = bridge
	s.selection++
	s.epfIssue = ""
}

func (s *service) selectEPF(ctx context.Context, store *profile.Store, enabled bool, owner bool) error {
	s.dumpEdit.Lock()
	defer s.dumpEdit.Unlock()
	s.mu.Lock()
	choice, options := s.dumpChoice, s.epfOptions
	pending := s.dumpRunning != nil && s.dumpRunning == s.dumpLast &&
		(s.dumpRunning.action == "apply" || s.dumpRunning.action == "restore")
	if choice.Path != "" || s.dumpActive != nil || pending {
		s.mu.Unlock()
		return errors.New("В разделе «Выгрузка» выберите подключение по HTTP или через EPF")
	}
	if s.source == "" || enabled && s.serve == nil || s.closing.Load() || s.ctx.Err() != nil {
		s.mu.Unlock()
		return errServiceUnavailable
	}
	target := sourceHTTP
	if enabled {
		target = sourceEPF
	}
	if s.source == target {
		s.mu.Unlock()
		return nil
	}
	if enabled && !s.mayStartEPFLocked(owner) {
		s.mu.Unlock()
		return errEPFExpertOwner
	}
	s.mu.Unlock()

	var bridge *guiBridge
	var err error
	if enabled {
		bridge, err = s.prepareBridge(options)
		if err != nil {
			return err
		}
	}
	if choice.Mode != "" {
		choice.Mode = target
		choice.Revision, err = store.SaveDump(ctx, choice)
	} else {
		err = store.SelectEPF(ctx, enabled)
	}
	if err != nil {
		if bridge != nil {
			bridge.stop()
		}
		return err
	}
	s.mu.Lock()
	s.dumpChoice = choice
	s.setSource(target)
	s.epf = bridge
	s.mu.Unlock()
	return nil
}

type epfView struct {
	Ready, Paired, Blocked, FileCode bool
	Port                             int        `json:",omitempty"`
	ExpiresAt                        *time.Time `json:",omitempty"`
	Issue                            string     `json:",omitempty"`
}

func (s *service) epfView(status epf.PairingStatus) epfView {
	v := epfView{Blocked: s.cliEPF, Issue: s.epfIssue, FileCode: s.epfOptions.Mode == profile.EPFFile}
	if s.cliEPF {
		v.Issue = errCLIUsesEPF.Error()
	}
	if s.source != sourceEPF || s.serve == nil {
		return v
	}
	if s.epf.ready(status) {
		v.Ready, v.Paired, v.Port = true, status.Paired, s.epf.port
		if !status.ExpiresAt.IsZero() {
			v.ExpiresAt = &status.ExpiresAt
		}
		return v
	}
	if status.Ready && v.FileCode {
		v.Issue = errEPFFilePairing.Error()
	}
	if v.Issue == "" {
		v.Issue = errEPFUnavailable.Error()
	}
	return v
}

type codeView struct {
	Value     string
	ExpiresAt time.Time
}

func (e *editor) configureEPF(w http.ResponseWriter, r *http.Request, action string, owner bool) {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	if e.service.closing.Load() || e.service.ctx.Err() != nil {
		reply(w, http.StatusServiceUnavailable, response{Error: "Настройки закрываются. Откройте их снова"})
		return
	}
	if action == "epf-code" {
		e.service.mu.Lock()
		defer e.service.mu.Unlock()
		if e.service.closing.Load() || e.service.ctx.Err() != nil {
			storeError(w, errServiceUnavailable)
			return
		}
		if e.service.epf == nil {
			err := errEPFUnavailable
			if e.service.cliEPF {
				err = errCLIUsesEPF
			}
			storeError(w, err)
			return
		}
		if e.service.epf.fileCode {
			reply(w, http.StatusConflict, response{Error: "В этом режиме код записывается в выбранный файл"})
			return
		}
		code, deadline, err := e.service.epf.bridge.PairingCode()
		if err != nil {
			storeError(w, err)
			return
		}
		reply(w, http.StatusOK, response{PairingCode: &codeView{Value: code, ExpiresAt: deadline}})
		return
	}
	mode := r.PostForm.Get("enabled")
	if mode != "true" && mode != "false" {
		reply(w, http.StatusBadRequest, response{Error: "Выберите состояние EPF"})
		return
	}
	if err := e.service.selectEPF(context.WithoutCancel(r.Context()), e.store, mode == "true", owner); err != nil {
		if errors.Is(err, errEPFExpertOwner) {
			reply(w, http.StatusForbidden, response{Error: err.Error()})
			return
		}
		storeError(w, err)
		return
	}
	p, err := e.store.ReadEditor(r.Context())
	if err != nil && !errors.Is(err, profile.ErrMissing) && !errors.Is(err, onec.ErrPublicationURL) {
		storeError(w, err)
		return
	}
	view := e.service.overview(p)
	view.SavedUnavailable = errors.Is(err, onec.ErrPublicationURL)
	reply(w, http.StatusOK, response{Overview: &view})
}
