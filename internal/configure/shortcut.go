package configure

import (
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
)

type shortcutPackage struct {
	Tag, SHA string
}

const ShortcutUpdateArg = "--shortcut-update"

var releaseTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
var errShortcutSource = errors.New("Не удалось подтвердить файл поставки. Снова откройте настройки из установленного плагина")
var errShortcutOccupied = errors.New("Папка Applications уже содержит ярлык с этим именем, или ярлык изменён. Проверьте ярлык в этой папке")
var errShortcutFiles = errors.New("Не удалось создать ярлык. Проверьте доступ на запись в личную папку Applications и повторите действие")

func (p shortcutPackage) valid() bool {
	hash, err := hex.DecodeString(p.SHA)
	return err == nil && len(hash) == 32 && releaseTag.MatchString(p.Tag)
}

func (e *editor) createShortcut(w http.ResponseWriter, chat chatEntry) {
	if !chat.Package.valid() {
		reply(w, http.StatusForbidden, response{Error: errShortcutSource.Error()})
		return
	}
	e.shortcutMu.Lock()
	defer e.shortcutMu.Unlock()
	if e.service.closing.Load() {
		reply(w, http.StatusConflict, response{Error: "Служба завершает работу. Откройте настройки заново"})
		return
	}
	location, err := installShortcut(e.store.Directory, chat.Package)
	if err != nil {
		reply(w, http.StatusConflict, response{Error: err.Error()})
		return
	}
	reply(w, http.StatusOK, response{ShortcutLocation: location})
}
