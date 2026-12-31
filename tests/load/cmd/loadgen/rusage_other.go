//go:build !unix

package main

import "time"

func usage() (time.Duration, int64) { return 0, 0 }
