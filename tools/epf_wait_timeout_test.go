package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/epf"
	"github.com/feenlace/mcp-1c/onec"
)

func TestEPFWaitErrorUsesActualBudget(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		err := &onec.TransportError{Source: onec.BaseEPF, Timeout: 5 * time.Minute, Err: &epf.WaitTimeoutError{Budget: 600 * time.Second, EarlierDeadline: earlier, Cause: context.DeadlineExceeded}}
		text := renderFailure("Ошибка", err)
		if !strings.Contains(text, "10m0s") || strings.Contains(text, "5m0s") {
			t.Fatal("wrong timeout", text)
		}
		if earlier && !strings.Contains(text, "вызывающей стороны") {
			t.Fatal("lost caller limit", text)
		}
		if !earlier && !strings.Contains(text, "Ожидание ответа, сек.") {
			t.Fatal("lost form remedy", text)
		}
	}
}

func TestEPFDeadlineBeforeEnqueue(t *testing.T) {
	bridge, err := epf.New(strings.Repeat("0", 64), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	client := onec.NewClient("epf://local", "", "", onec.WithBaseSource(onec.BaseEPF), onec.WithTransportManagedTimeout())
	client.HTTPClient.Transport = bridge
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	result, err := NewConfigurationInfoHandler(client)(ctx, nil)
	if err != nil || result == nil || !result.IsError {
		t.Fatalf("expected an operational refusal, got %v", err)
	}
	text := resultText(t, result)
	if !strings.Contains(text, "Истёк срок вызова 1С через EPF") || !strings.Contains(text, "Проверьте") || !strings.Contains(text, context.DeadlineExceeded.Error()) {
		t.Errorf("missing EPF deadline or cause: %s", text)
	}
	for _, wrong := range []string{"веб-сервер", "--request-timeout", "5m0s", "задаёт сам сервер", "Результат уже начатой операции", "сопряжение"} {
		if strings.Contains(text, wrong) {
			t.Errorf("expired context misattributed to %q", wrong)
		}
	}
}
