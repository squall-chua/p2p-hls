//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Shell scripts stand in for the program.
func TestInstallUpdateKeepsTheOldProgramUnlessTheNewOneStarts(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		ok     bool
	}{
		"starts":  {"#!/bin/sh\nprintf http://127.0.0.1:1 > \"$1\"\nsleep 5\n", true},
		"crashes": {"#!/bin/sh\nexit 1\n", false},
		"hangs":   {"#!/bin/sh\n: > \"$1\"\nexec sleep 60\n", false},
		"garbage": {"\x00\x01", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			exe, staged, instance := filepath.Join(dir, "app"), filepath.Join(dir, "app.new"), filepath.Join(dir, "running")
			require.NoError(t, os.WriteFile(exe, []byte("old"), 0o755))
			require.NoError(t, os.WriteFile(staged, []byte(tc.script), 0o755))
			require.NoError(t, os.WriteFile(instance, []byte("http://127.0.0.1:2"), 0o600)) // ours; not a sign of life
			require.Equal(t, tc.ok, installUpdate(exe, staged, instance, []string{instance}, 2*time.Second))
			got, err := os.ReadFile(exe)
			require.NoError(t, err)
			if tc.ok {
				require.Equal(t, tc.script, string(got))
				return
			}
			require.Equal(t, "old", string(got))
			require.NoFileExists(t, instance)
			require.NoFileExists(t, staged)
		})
	}
}
