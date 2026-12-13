// Package jsonrpc holds the JSON-RPC 2.0 envelope and error codes MCP uses.
package jsonrpc

import (
	"bytes"
	"encoding/json"
)

const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	Internal       = -32603
	HeaderMismatch = -32020
	// MCP Events error codes.
	NotFound         = -32023
	CallbackEndpoint = -32027
)

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func Errorf(code int, message string, data any) *Error {
	return &Error{Code: code, Message: message, Data: data}
}

type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (r Request) ValidEnvelope() bool {
	if r.JSONRPC != "2.0" {
		return false
	}
	if len(r.ID) == 0 {
		return true
	}
	var id any
	dec := json.NewDecoder(bytes.NewReader(r.ID))
	dec.UseNumber()
	if err := dec.Decode(&id); err != nil {
		return false
	}
	switch id.(type) {
	case nil, string, json.Number:
		return true
	}
	return false
}

type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}
