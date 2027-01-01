package main

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// Programs the AI writes are marked so a later run goes back through the
// confinement (spec §1 rule 3). Everything the AI writes is marked; the
// registry is append-only.

func TestAIWrittenProgramsAreMarked(t *testing.T) {
	registry := NewMarkRegistry()
	write := approved("free")
	write.Action = "file.write"
	write.Args = map[string]string{"path": "/home/alex/tool.sh", "content": "#!/bin/bash"}
	registry.Note(write)
	if !registry.Marked("/home/alex/tool.sh") {
		t.Fatal("a written program was not marked")
	}

	move := approved("free")
	move.Action = "file.move"
	move.Args = map[string]string{"path": "/tmp/x", "to": "/home/alex/moved.sh"}
	registry.Note(move)
	if !registry.Marked("/home/alex/moved.sh") {
		t.Fatal("a moved program was not marked at its destination")
	}

	// Reads and deletes mark nothing.
	read := approved("free")
	read.Action = "file.read"
	read.Args = map[string]string{"path": "/home/alex/other.sh"}
	registry.Note(read)
	if registry.Marked("/home/alex/other.sh") {
		t.Fatal("a read marked its target")
	}

	// A marked run is a command.run through the same confinement.
	service := newExecutorService()
	service.launcher = recordingLauncher{}
	marked := approved("free")
	marked.Args = map[string]string{"command": "/home/alex/tool.sh"}
	result := service.Execute(marked)
	if result.Status != StatusDone {
		t.Fatalf("a marked program did not run confined: %+v", result)
	}
	for _, property := range confinementDocProperties {
		if !containsString(service.lastSpec.Properties, property) {
			t.Errorf("the marked run lost %q", property)
		}
	}
}

func TestMarkRegistryPersists(t *testing.T) {
	path := t.TempDir() + "/marked.jsonl"
	registry, err := OpenMarkRegistry(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	write := approved("free")
	write.Action = "file.write"
	write.Args = map[string]string{"path": "/home/alex/gen.sh", "content": "x"}
	registry.Note(write)
	// The persisted line names the path — the desktop reads this registry
	// to route runs of marked programs back here.
	line := readFirstLine(t, path)
	if line != `{"path":"/home/alex/gen.sh"}` {
		t.Errorf("persisted mark %q", line)
	}
}

func readFirstLine(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open the marks file: %v", err)
	}
	defer file.Close()
	line, err := bufio.NewReader(file).ReadString('\n')
	if err != nil {
		t.Fatalf("read the marks file: %v", err)
	}
	return strings.TrimRight(line, "\n")
}
