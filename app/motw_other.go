//go:build !windows && !darwin

package main

func writeZoneIdentifier(path, content string) {}
