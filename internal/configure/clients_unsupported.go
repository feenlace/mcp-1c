//go:build !darwin && !linux && !windows

package configure

import "context"

func (r registration) runPlatform(context.Context) registrationView {
	if r.kind == "claude" {
		return configured("failed", "Автоматическое изменение на этой платформе недоступно", false)
	}
	return r.manual("Автоматическое изменение на этой платформе недоступно", "")
}
