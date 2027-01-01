package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

// The executor handoff (T6): after the reason is logged, the approved
// action is forwarded to the executor over its socket, and the executor's
// outcome is the action's outcome. The wire structs mirror
// services/executor/protocol.go field for field — both crates pin the shape
// with their own protocol tests, so neither can drift silently.

// ExecutorRequest is one approved action as the executor receives it.
type ExecutorRequest struct {
	Schema     int               `json:"schema"`
	Request    string            `json:"request"`
	Chat       string            `json:"chat"`
	User       string            `json:"user"`
	Action     string            `json:"action"`
	Args       map[string]string `json:"args"`
	Impetus    Impetus           `json:"impetus"`
	Permission string            `json:"permission"`
	Domain     string            `json:"domain,omitempty"`
	Host       string            `json:"host,omitempty"`
	Undo       string            `json:"undo,omitempty"`
}

// ExecutorResult is the executor's answer.
type ExecutorResult struct {
	Schema  int    `json:"schema"`
	Request string `json:"request"`
	Status  string `json:"status"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Exit    int    `json:"exit"`
	Output  string `json:"output,omitempty"`
	Undo    string `json:"undo,omitempty"`
}

// ExecutorClient is the seam; nil keeps the T5 stub behavior.
type ExecutorClient interface {
	Execute(request ExecutorRequest) (ExecutorResult, error)
}

// SocketExecutorClient speaks the executor's socket contract.
type SocketExecutorClient struct {
	path string
}

// NewSocketExecutorClient wires a client to the executor's socket.
func NewSocketExecutorClient(path string) *SocketExecutorClient {
	return &SocketExecutorClient{path: path}
}

// Execute forwards one approved action and awaits the outcome.
func (c *SocketExecutorClient) Execute(request ExecutorRequest) (ExecutorResult, error) {
	line, err := json.Marshal(request)
	if err != nil {
		return ExecutorResult{}, fmt.Errorf("cannot encode the approved action: %w", err)
	}
	connection, err := net.Dial("unix", c.path)
	if err != nil {
		return ExecutorResult{}, fmt.Errorf("cannot reach the executor: %w", err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		return ExecutorResult{}, err
	}
	if _, err := connection.Write(append(line, '\n')); err != nil {
		return ExecutorResult{}, fmt.Errorf("cannot send to the executor: %w", err)
	}
	answer, err := bufio.NewReader(connection).ReadString('\n')
	if err != nil {
		return ExecutorResult{}, fmt.Errorf("the executor did not answer: %w", err)
	}
	var result ExecutorResult
	decoder := json.NewDecoder(bytes.NewReader([]byte(answer)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return ExecutorResult{}, fmt.Errorf("the executor's answer is not the contract: %w", err)
	}
	return result, nil
}
