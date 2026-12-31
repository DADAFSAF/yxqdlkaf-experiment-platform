package config

import (
	_ "embed"
	"errors"
	"strconv"
	"strings"
)

// LocalConsoleNginx is the loopback-only static Console configuration for this binary.
//
//go:embed console-local.nginx.conf
var LocalConsoleNginx string

// ApplicationPort selects the port from the application settings.
const ApplicationPort = -1

// ConsoleProxy keeps the browser origin fixed and changes only the API upstream.
func ConsoleProxy(port int) (string, error) {
	if port == ApplicationPort {
		settings, err := loadApplication()
		if err != nil {
			return "", err
		}
		port = settings.Port
	}
	if port < 1 || port > 65535 || port == 4287 {
		return "", errors.New("invalid API port or conflict with local Console listener")
	}
	return strings.ReplaceAll(LocalConsoleNginx, "127.0.0.1:8095", "127.0.0.1:"+strconv.Itoa(port)), nil
}
