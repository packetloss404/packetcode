package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"unicode/utf8"
)

// Bound reply traffic separately from bytes. Each interleaved server
// request (including a ping) needs its own POST under the MCP protocol.
const maxRemoteServerRequests = 16

// Read only through a complete response event. Waiting for EOF after that
// would hang on a server that leaves the stream open. Bound each event's
// raw bytes, including comments and discarded fields, before appending them.
func (t *httpTransport) readEvents(ctx context.Context, body *io.LimitedReader, id int64, session string) (json.RawMessage, error) {
	maxBytes := t.bound.validated.ResourceLimits().MaxEventBytes
	reader := bufio.NewReaderSize(body, min(4096, maxBytes))
	var line, data []byte
	var cr, hasData bool
	used := 0
	first := true
	replies := 0
	reply := func(requestID json.RawMessage, method string) error {
		replies++
		if replies > maxRemoteServerRequests {
			return errRemoteLimit
		}
		return t.reply(ctx, session, requestID, method)
	}
	for {
		b, err := reader.ReadByte()
		if err != nil {
			// EOF does not complete a partial event.
			return nil, errRemoteProtocol
		}
		used++
		if body.N == 0 || used > maxBytes {
			return nil, errRemoteLimit
		}
		if cr && b == '\n' {
			cr = false
			if used == 1 { // LF of the previous event's final CRLF
				used = 0
			}
			continue
		}
		cr = b == '\r'
		if !cr && b != '\n' {
			line = append(line, b)
			continue
		}
		if !utf8.Valid(line) {
			return nil, errRemoteProtocol
		}
		if first {
			first = false
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
		}
		if len(line) != 0 {
			field, value, _ := bytes.Cut(line, []byte(":"))
			if string(field) == "data" {
				if hasData {
					data = append(data, '\n')
				}
				hasData = true
				data = append(data, bytes.TrimPrefix(value, []byte(" "))...)
			}
			line = line[:0]
			continue
		}
		used = 0
		if !hasData {
			continue // SSE comment or keepalive
		}
		result, err := decodeWireResponse(data, id, reply)
		if err != nil || result != nil {
			return result, err
		}
		data = data[:0]
		hasData = false
	}
}

// Strict envelopes prevent ambiguous IDs/methods, repeated result fields
// and batch responses. The application validates each method's result.
func rpcFields(payload []byte) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errRemoteProtocol
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		k, err := decoder.Token()
		key, ok := k.(string)
		if err != nil || !ok || fields[key] != nil || len(fields) >= 6 {
			return nil, errRemoteProtocol
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, errRemoteProtocol
		}
		fields[key] = value
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, errRemoteProtocol
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errRemoteProtocol
	}
	return fields, nil
}

func decodeWireResponse(payload []byte, id int64, reply func(json.RawMessage, string) error) (json.RawMessage, error) {
	msg, err := rpcFields(payload)
	if err != nil || string(msg["jsonrpc"]) != `"2.0"` {
		return nil, errRemoteProtocol
	}
	if method := msg["method"]; method != nil {
		var name string
		if reply == nil || msg["result"] != nil || msg["error"] != nil || json.Unmarshal(method, &name) != nil || name == "" {
			return nil, errRemoteProtocol
		}
		if p := msg["params"]; p != nil && p[0] != '{' {
			return nil, errRemoteProtocol
		}
		if requestID := msg["id"]; requestID != nil {
			return nil, reply(requestID, name)
		}
		// Ignore progress and logging notifications. Never forward their
		// content to the model or transcript.
		return nil, nil
	}
	if len(msg) != 3 || !bytes.Equal(msg["id"], fmtInt64(id)) {
		return nil, errRemoteProtocol
	}
	if result := msg["result"]; result != nil && result[0] == '{' {
		return result, nil
	}
	fields, err := rpcFields(msg["error"])
	if err != nil || len(fields["message"]) == 0 || fields["message"][0] != '"' {
		return nil, errRemoteProtocol
	}
	code := fields["code"]
	if len(code) == 0 || code[0] == '"' {
		return nil, errRemoteProtocol
	}
	if _, err := numericID(code); err != nil {
		return nil, errRemoteProtocol
	}
	return nil, errRemoteRPC
}

// MCP may interleave a server ping with a POST's SSE response. Send a
// single response to the same pinned origin under the original deadline.
// Never execute server-initiated requests.
func (t *httpTransport) reply(ctx context.Context, session string, id json.RawMessage, method string) error {
	if id[0] != '"' {
		if _, err := numericID(id); err != nil {
			return errRemoteProtocol
		}
	}
	message := Response{JSONRPC: JSONRPCVersion, ID: id}
	if method == "ping" {
		message.Result = json.RawMessage("{}")
	} else {
		message.Error = &ErrorObj{Code: ErrCodeMethodNotFound, Message: "method not supported"}
	}
	body, err := json.Marshal(message)
	if err != nil {
		return errRemoteProtocol
	}
	resp, err := t.roundTrip(ctx, http.MethodPost, body, session, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if _, err := responseSession(resp.Header, session, false); err != nil {
		return err
	}
	return checkAccepted(ctx, resp)
}
