package configure

import "errors"

var errManualStarting = errors.New("Служба запускается. Повторите вызов")
var errManualClosing = errors.New("Служба завершает работу. Снова откройте настройки или подключитесь к службе")

func (s *service) beginHandoffWork() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startingHandoff {
		return errManualStarting
	}
	if s.manualAccepted {
		return errManualClosing
	}
	s.activeHandoffWork++
	return nil
}

func (s *service) endHandoffWork() {
	s.mu.Lock()
	s.activeHandoffWork--
	s.mu.Unlock()
}

func handoffGUIWork(name string) bool {
	switch name {
	case "probe", "save", "diagnostics-options", "diagnostics-cache", "dump-action", "project-options",
		"extension-install", "theme", "shortcut", "shortcut-opened", "shortcut-update", "codex-switch",
		"claude-cutover", "epf-options", "epf", "epf-code", "retry":
		return true
	}
	return false
}
