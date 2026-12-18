// Package mcp — Streamable HTTP, stateless JSON-RPC 2.0 (IQD-MCP-001/004/005).
// Своя минимальная реализация, чтобы поведение (401 вместо HTML, полная валидация Mcp-* заголовков
// против тела, детерминированный tools/list) было под нашим контролем и тестируемым.
package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Request — один JSON-RPC запрос. id может отсутствовать (нотификация).
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Error — JSON-RPC ошибка (структурная), ошибки инструментов идут в isError-результате.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Response — ответ на запрос.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Коды JSON-RPC 2.0.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeRPCInternal    = -32603
)

// DecodeReq читает одиночный запрос (batch в stateless не поддерживается — спецификация его удалила).
func DecodeReq(body []byte) (Request, *Error) {
	var r Request
	if err := json.Unmarshal(body, &r); err != nil {
		return r, &Error{Code: CodeParseError, Message: "некорректный JSON"}
	}
	if r.JSONRPC != "2.0" {
		return r, &Error{Code: CodeInvalidRequest, Message: "ожидается jsonrpc 2.0"}
	}
	if r.Method == "" {
		return r, &Error{Code: CodeInvalidRequest, Message: "нет method"}
	}
	return r, nil
}

// HeaderCheck — IQD-MCP-004: Mcp-Method и Mcp-Name обязаны совпадать с телом.
// Права проверяются по телу; заголовки — только для маршрутизации кеша и аудита.
func HeaderCheck(hMethod, hName string, r Request) *Error {
	if hMethod == "" && hName == "" {
		return &Error{Code: CodeInvalidRequest, Message: "заголовки Mcp-Method/Mcp-Name обязательны"}
	}
	if hMethod != "" && !strings.EqualFold(hMethod, r.Method) {
		return &Error{Code: CodeInvalidParams, Message: "Mcp-Method не совпадает с телом"}
	}
	bodyName := paramsName(r.Params)
	if hName != "" {
		if bodyName == "" && r.Method == "tools/call" {
			return &Error{Code: CodeInvalidParams, Message: "Mcp-Name передан, но в теле нет name"}
		}
		if !strings.EqualFold(hName, bodyName) {
			return &Error{Code: CodeInvalidParams, Message: "Mcp-Name не совпадает с телом"}
		}
	}
	return nil
}

func paramsName(raw json.RawMessage) string {
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &p)
	return p.Name
}

func fmtReqID(id json.RawMessage) string {
	if len(id) == 0 {
		return "null"
	}
	return string(id)
}

// NewErrorResponse собирает ответ об ошибке с сохранением id (или null).
func NewErrorResponse(id json.RawMessage, e *Error) []byte {
	b, _ := json.Marshal(Response{JSONRPC: "2.0", ID: id, Error: e})
	if len(id) == 0 {
		b = []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":null,"error":{"code":%d,"message":%q}}`, e.Code, e.Message))
	}
	return b
}
