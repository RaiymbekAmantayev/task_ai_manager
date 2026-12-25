package app

import "time"

func durationSeconds(s int64) time.Duration {
	if s <= 0 {
		return 7 * 24 * time.Hour
	}
	return time.Duration(s) * time.Second
}

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }
