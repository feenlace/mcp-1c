package installer

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

const serverDNSLabel = `[A-Za-z0-9](?:[A-Za-z0-9_-]{0,61}[A-Za-z0-9])?`
const serverRefDelimiters = "\\/:;=@?&#<>%{}[]|^`"

var serverDNSName = regexp.MustCompile(`^` + serverDNSLabel + `(?:\.` + serverDNSLabel + `)*$`)

type ServerInstallTarget struct {
	endpoint, ref string
}

// ParseServerInstallTarget validates the server endpoint and registration name separately.
func ParseServerInstallTarget(endpoint, ref string) (ServerInstallTarget, *InvalidFirstInstallInput) {
	host, port, hasPort := strings.Cut(endpoint, ":")
	if !validInstallServerHost(host) || (hasPort && !validInstallServerPort(port)) {
		return ServerInstallTarget{}, &InvalidFirstInstallInput{"server", "Укажите имя сервера или IPv4 и при необходимости порт. Для ручной установки откройте нужную базу в Конфигураторе."}
	}
	if ref == "" || strings.TrimSpace(ref) != ref || strings.ContainsAny(ref, serverRefDelimiters) || !validDesignerOperand(ref, true) {
		return ServerInstallTarget{}, &InvalidFirstInstallInput{"ref", "Укажите имя базы из её свойств в окне запуска 1С. Для ручной установки откройте нужную базу в Конфигураторе."}
	}
	return ServerInstallTarget{endpoint: endpoint, ref: ref}, nil
}

func validInstallServerHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Is4()
	}
	lastLabel := host[strings.LastIndexByte(host, '.')+1:]
	return len(host) <= 253 && serverDNSName.MatchString(host) && strings.Trim(lastLabel, "0123456789") != ""
}

func validInstallServerPort(port string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0 && strconv.FormatUint(n, 10) == port
}

// DesignerAddress returns the single /S operand with the selected spelling.
func (t ServerInstallTarget) DesignerAddress() string { return t.endpoint + "/" + t.ref }

func serverInstallLockIdentity(address string) string {
	legacy := strings.TrimSpace(address)
	endpoint, ref, ok := strings.Cut(legacy, "/")
	if !ok {
		endpoint, ref, ok = strings.Cut(legacy, `\`)
	}
	if ok {
		if target, err := ParseServerInstallTarget(endpoint, ref); err == nil {
			// Use the original CLI delimiter so an ordinary backslash address keeps its lock.
			return strings.ToLower(strings.TrimSuffix(target.endpoint, ":1541") + `\` + target.ref)
		}
	}
	return strings.ToLower(legacy)
}
