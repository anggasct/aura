//go:build !linux

package main

import "errors"

func verifyConnectorSandbox() error {
	return errors.New("sandboxed built-in connectors require Linux")
}
