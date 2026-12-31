package engine

import "syscall"

const sfDataless = 0x40000000 // SF_DATALESS: an iCloud placeholder; reading it would download it

func dataless(s *syscall.Stat_t) bool { return s.Flags&sfDataless != 0 }
