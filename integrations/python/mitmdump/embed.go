// Package mitmdump supplies a versioned add-on for a deployment-installed tool.
package mitmdump

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
)

//go:embed record.py replay.py
var bundled embed.FS

// Recorder returns the packaged capture script and its release digest.
func Recorder() ([]byte, string, error) { return addon("record.py") }

func addon(name string) ([]byte, string, error) {
	body, err := bundled.ReadFile(name)
	if err != nil {
		return nil, "", err
	}
	body = bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
	sum := sha256.Sum256(body)
	return body, hex.EncodeToString(sum[:]), nil
}

// Replay returns the packaged replay script and its release digest.
func Replay() ([]byte, string, error) { return addon("replay.py") }

//go:embed import_flow.py
var importer string

// Importer returns the fixed offline sample converter.
func Importer() string { return importer }
