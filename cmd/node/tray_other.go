//go:build !windows

package main

func startTray(_, _ func()) {}

func showError(string) {}

func showWindow(_, _ string, _ func()) bool { return false }

func letOthersTakeFocus() {}
