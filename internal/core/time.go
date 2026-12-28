package core

import "time"

func NowISO() string { return time.Now().Format(time.RFC3339) }
func nowISO() string { return NowISO() }
