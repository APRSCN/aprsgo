package wait

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestSocketBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b SocketBackoff
		stop := make(chan struct{})
		check := func(want time.Duration) {
			t.Helper()
			start := time.Now()
			if !b.Wait(stop) || time.Since(start) != want {
				t.Fatalf("waited %s, want %s", time.Since(start), want)
			}
		}
		for _, ms := range []int{5, 10, 20, 40, 80, 160, 320, 640, 1000, 1000} {
			check(time.Duration(ms) * time.Millisecond)
		}
		start := time.Now()
		done := make(chan bool, 1)
		go func() { done <- b.Wait(stop) }()
		synctest.Wait()
		close(stop)
		if <-done || time.Since(start) != 0 {
			t.Fatal("shutdown did not interrupt the delay")
		}
		stop = make(chan struct{})
		b.Reset()
		check(5 * time.Millisecond)
	})
}
