//go:build !linux

package main

func startService(string) (bool, error) { return false, nil }
