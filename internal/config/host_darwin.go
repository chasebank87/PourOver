//go:build darwin

package config

import "golang.org/x/sys/unix"

func macOSProductVersion() string {
	v, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return ""
	}
	return v
}
