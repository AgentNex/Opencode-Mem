// Package jsonio writes the JSON envelope shared by the CLI and HTTP API.
//
// Every document is a single JSON object followed by a newline:
//
//	{"ok":true,"data":...}
//	{"ok":false,"error":{"code":"...","message":"..."}}
//
// Lists are carried in the data field as {"items":[...],"total":n,"limit":n,"offset":n}.
package jsonio

import (
	"encoding/json"
	"io"
)

// Envelope is the top-level JSON document returned by every command.
type Envelope struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error *Error `json:"error,omitempty"`
}

// Error describes a failed request.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// List is the page envelope for collections.
type List struct {
	Items  any `json:"items"`
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

func encode(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// Write encodes a successful envelope carrying data.
func Write(w io.Writer, data any) error {
	return encode(w, Envelope{OK: true, Data: data})
}

// WriteError encodes a failed envelope carrying a machine-readable code and a
// human-readable message.
func WriteError(w io.Writer, code, message string) error {
	return encode(w, Envelope{OK: false, Error: &Error{Code: code, Message: message}})
}

// WriteList encodes a successful envelope carrying a page of items.
func WriteList[T any](w io.Writer, items []T, total, limit, offset int) error {
	if items == nil {
		items = []T{}
	}
	return Write(w, List{Items: items, Total: total, Limit: limit, Offset: offset})
}
