package config

import _ "embed"

// LocalConsoleNginx is the loopback-only static Console configuration for this binary.
//
//go:embed console-local.nginx.conf
var LocalConsoleNginx string
