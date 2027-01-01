package main

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// decode.go — strict wire decoding. Unknown fields are refused on every
// message this service accepts: the caller must not be able to smuggle in
// fields the contract does not have (spec §3: "refuses unknown fields in
// action requests"). A rejected message must never partially influence state.

// decodeActionRequest decodes one request line strictly.
func decodeActionRequest(line []byte) (ActionRequest, error) {
	var request ActionRequest
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return ActionRequest{}, fmt.Errorf("the request is not a valid action request: %w", err)
	}
	if request.Schema != SchemaVersion {
		return ActionRequest{}, fmt.Errorf("schema %d is not %d", request.Schema, SchemaVersion)
	}
	if request.Request == "" || request.Chat == "" || request.User == "" || request.Action == "" {
		return ActionRequest{}, fmt.Errorf("request, chat, user and action are required")
	}
	if request.Impetus.Why == "" {
		return ActionRequest{}, fmt.Errorf("impetus.why is required: every action names its reason")
	}
	return request, nil
}

// decodeDecision decodes one desktop decision strictly.
func decodeDecision(line []byte) (Decision, error) {
	var decision Decision
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decision); err != nil {
		return Decision{}, fmt.Errorf("the message is not a valid decision: %w", err)
	}
	if decision.Schema != SchemaVersion {
		return Decision{}, fmt.Errorf("schema %d is not %d", decision.Schema, SchemaVersion)
	}
	if decision.Request == "" || decision.User == "" || decision.Decision == "" || decision.Via == "" {
		return Decision{}, fmt.Errorf("request, user, decision and via are required")
	}
	return decision, nil
}

// decodeSessionMessage decodes one desktop-session message strictly.
func decodeSessionMessage(line []byte) (SessionMessage, error) {
	var message SessionMessage
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&message); err != nil {
		return SessionMessage{}, fmt.Errorf("the message is not a valid session message: %w", err)
	}
	if message.Schema != SchemaVersion {
		return SessionMessage{}, fmt.Errorf("schema %d is not %d", message.Schema, SchemaVersion)
	}
	if message.Kind == "" {
		return SessionMessage{}, fmt.Errorf("kind is required")
	}
	return message, nil
}

// decodePermissionRequest decodes one permission request strictly, for the
// desktop side of the contract and for the tests that judge what the user is
// shown.
func decodePermissionRequest(line []byte) (PermissionRequest, error) {
	var request PermissionRequest
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return PermissionRequest{}, fmt.Errorf("the message is not a valid permission request: %w", err)
	}
	if request.Schema != SchemaVersion {
		return PermissionRequest{}, fmt.Errorf("schema %d is not %d", request.Schema, SchemaVersion)
	}
	return request, nil
}

// marshalResult encodes the result the way the wire contract shows it.
func marshalResult(result ActionResult) ([]byte, error) {
	line, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("cannot encode the result: %w", err)
	}
	return line, nil
}

// marshalPermissionRequest encodes a permission request for the desktop.
func marshalPermissionRequest(request PermissionRequest) ([]byte, error) {
	line, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("cannot encode the permission request: %w", err)
	}
	return line, nil
}
