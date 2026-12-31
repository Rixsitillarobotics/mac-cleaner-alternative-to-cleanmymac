//go:build !darwin

package engine

import "syscall"

func dataless(s *syscall.Stat_t) bool { return false }
