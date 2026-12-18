// Package tools — каталог инструментов IQD. Компактный набор (IQD-06): агенту проще выбирать.
// Ни один инструмент не принимает shell, SQL, путей файловой системы или грантов (IQD-SCOPE-004).
package tools

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/mcp"
	"github.com/aqplatform/iqdeploymcp/internal/runtime"
	"github.com/aqplatform/iqdeploymcp/internal/secrets"
)

// Deps — всё, что нужно инструментам. Передаётся при построении каталога (без глобального состояния).
type Deps struct {
	L      *ledger.Ledger
	Cfg    config.Config
	Docs   map[string]string
	ExecOK func() bool // исполнитель готов (ворк 003); nil — неизвестно = false
	RT     *runtime.Engine
	Sec    *secrets.Store
	Ctx    func(ctx context.Context) Call
}

// Call — проверенный ключ и trace текущего вызова (кладётся в контекст пакетом api).
type Call struct {
	Trace string
	Via   string
	Key   auth.Key
}

type callKey struct{}

// WithCall кладёт контекст вызова в ctx.
func WithCall(ctx context.Context, c Call) context.Context {
	return context.WithValue(ctx, callKey{}, c)
}

func callOf(ctx context.Context) Call {
	c, _ := ctx.Value(callKey{}).(Call)
	return c
}

// Handler — сигнатура инструмента mcp.Tool.
type Handler = func(ctx context.Context, in json.RawMessage) (*mcp.ToolResult, *mcp.Error)

// emptyObject — строгая схема без параметров.
var emptyObject = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)

// Build возвращает каталог для конкретных зависимостей.
func Build(d Deps) []mcp.Tool {
	list := []mcp.Tool{
		toolCapabilities(d),
		toolNodeHealth(d),
		toolIntegrationCheck(d),
		toolListDocs(d),
		toolReadDoc(d),
	}
	list = append(list, runtimeTools(d)...)
	return append(list, secretTools(d)...)
}

// NeedCap — проверка capability внутри инструмента: права берутся только из проверенного scope.
func NeedCap(c Call, cap string) *mcp.StepErr {
	if cap == "" || c.Key.Has(cap) {
		return nil
	}
	return &mcp.StepErr{
		Code: mcp.CodeForbidden, Stage: "authorize", Reason: "у ключа нет права " + cap,
		RequiredAction: "Попросить администратора выдать ключ со scope, включающим " + cap,
		DocRef:         "IQD-KEY-001", Actor: "human",
	}
}

// Trace текущего вызова (для аудита и ответов).
func trace(ctx context.Context) string { return callOf(ctx).Trace }

// SortedCaps — детерминированный вывод списка capability.
func SortedCaps(caps []string) []string {
	out := append([]string(nil), caps...)
	sort.Strings(out)
	return out
}
