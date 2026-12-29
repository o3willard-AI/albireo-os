package main

import (
	"fmt"
	"net"
)

// loopbackOnly refuses a listen address that anything but this machine could
// reach. The configurator can wipe a disk and register an SSH key, so being
// reachable from the network is a defect, not a feature.
func loopbackOnly(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("listen address %q: %w", address, err)
	}
	if host == "" {
		return fmt.Errorf("listen address %q has no host: it would accept connections from anywhere", address)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		if host == "localhost" {
			return nil
		}
		return fmt.Errorf("listen address %q is not a loopback address", address)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf("listen address %q is not a loopback address", address)
	}
	return nil
}
