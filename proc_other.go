//go:build !unix

package gpy

import "time"

func cpuTime() time.Duration { return 0 }
