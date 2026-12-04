//go:build !darwin

package main

import "os"

func publishNew(staged, destination string) error {
	return os.Link(staged, destination)
}
