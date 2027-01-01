package main

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// decode.go — strict wire decoding for the executor's one input message.
// The executor's behavior is derived from the action fields alone; a field
// the contract does not have can never steer it.

// The closed permission vocabulary the action service reports. Each one
// maps to a sandbox network policy (policy.go).
var permissions = map[string]bool{
	"free":    true,
	"website": true,
	"remote":  true,
	"dmz":     true,
	"payment": true,
	"yolo":    true,
}

// decodeExecutorRequest decodes one approved action strictly.
func decodeExecutorRequest(line []byte) (ExecutorRequest, error) {
	var request ExecutorRequest
	if err := strictDecode(line, &request); err != nil {
		return ExecutorRequest{}, fmt.Errorf("the message is not a valid executor request: %w", err)
	}
	if request.Schema != SchemaVersion {
		return ExecutorRequest{}, fmt.Errorf("schema %d is not %d", request.Schema, SchemaVersion)
	}
	if request.Request == "" || request.Chat == "" || request.User == "" || request.Action == "" {
		return ExecutorRequest{}, fmt.Errorf("request, chat, user and action are required")
	}
	if !permissions[request.Permission] {
		return ExecutorRequest{}, fmt.Errorf("permission %q is not in the vocabulary", request.Permission)
	}
	if request.Impetus.Why == "" {
		return ExecutorRequest{}, fmt.Errorf("impetus.why is required: the action is already logged with a reason")
	}
	return request, nil
}

// marshalResult encodes the executor's answer.
func marshalResult(result ExecutorResult) ([]byte, error) {
	line, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("cannot encode the result: %w", err)
	}
	return line, nil
}

// strictDecode decodes with unknown fields refused.
func strictDecode(line []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}
