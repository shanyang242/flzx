//go:build !linux

package main

import "errors"

func runUpdater() error { return errors.New("在线升级服务只支持 Linux") }

func startService(string) (bool, error) { return false, nil }
