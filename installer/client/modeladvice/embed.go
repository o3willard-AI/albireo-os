package modeladvice

import (
	"embed"
	"fmt"
)

// The list and its manifest are compiled into the client, so the copy the
// installer reads is the copy it was built with. Load checks the copy on disk
// against the manifest that ships beside it *and* against the compiled-in pin;
// Embedded checks the same things without touching the filesystem.
//
//go:embed advice-list.json advice-list.sha256
var embeddedFiles embed.FS

// EmbeddedBytes returns the advice list exactly as it was compiled in.
func EmbeddedBytes() []byte {
	b, err := embeddedFiles.ReadFile(ListFile)
	if err != nil {
		return nil // the embed directive guarantees the file; nothing to report to a caller
	}
	return b
}

// Embedded decodes the compiled-in list after checking it against the
// compiled-in manifest and the pin. It is what the installer falls back to when
// the on-disk copy is missing or has been tampered with, and it is what the
// build's self-check runs.
func Embedded() (*List, error) {
	data, err := embeddedFiles.ReadFile(ListFile)
	if err != nil {
		return nil, fmt.Errorf("embedded %s: %w", ListFile, err)
	}
	manifest, err := embeddedFiles.ReadFile(ManifestFile)
	if err != nil {
		return nil, fmt.Errorf("embedded %s: %w", ManifestFile, err)
	}
	if err := verifyWithManifest(data, manifest, ListFile); err != nil {
		return nil, err
	}
	return Decode(data)
}
